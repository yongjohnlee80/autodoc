package mail

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/yongjohnlee80/golib/errs"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// FallbackJob is one delivery that fell back (docs/decisions/crew.md#the-fallback-exactly-once): not
// received in time, it is the user's to know of. Nothing is typed for it, by any host: what is typed into
// an agent may land in a question it is showing, and answer it.
//
//   - An agent that reads its own mail (crew.ReadsItsMail): the job is a notice that the mail waits
//     (FallbackUserTold), and the delivery stays queued for the agent's receive.
//   - Any other: the delivery is withdrawn, and the user has its text (FallbackUnknown).
//
// Both are ended as they are made. An earlier daemon made jobs for hosts to type, open (offered) → leased
// (a host took it) → done | unknown; those it left are ended unoffered (endLeft).
type FallbackJob struct {
	ID         string
	Delivery   string // one job a delivery, ever
	Message    string
	Recipient  string // profile id
	Host       string // the recipient's scope: a Host's ID is the scope it holds
	State      string // JobDone | JobUnknown; an earlier daemon's, JobOpen | JobLeased too
	Lease      string
	LeaseUntil *int64
	Tries      int64 // the leases an earlier daemon gave
	Created    int64
	DoneAt     *int64
	Outcome    FallbackOutcome // FallbackUserTold, or as a host reported it; "" for a notice that is void
}

// Void is whether j is a notice whose session is gone, or one that an earlier daemon made for a host to
// type and that none did (endNotice): its delivery may have another, which takes its place.
func (j FallbackJob) Void() bool { return j.State == JobDone && j.Outcome == "" }

// A fallback job's states.
const (
	JobOpen    = "open"
	JobLeased  = "leased"
	JobDone    = "done"
	JobUnknown = "unknown"
)

// When a delivery falls back (docs/decisions/crew.md#the-fallback-exactly-once): it was never
// leased, its recipient has a live session, and, counted from the later of the message's creation
// and that session's start, either fallbackUnreachable has passed with the session unreachable, or
// FallbackAfter has. From the session's start too, so a message that waited across its recipient's
// restart gets the whole window in the new session.
const fallbackUnreachable = 30 * time.Second

// FallbackAfter is how long a delivery to a reachable live session waits to be received before it
// falls back. Its own window, longer than a ring's (crew.WakeUnanswered): an agent busy in a long
// step is rung again after each unanswered wait, backing off (at 0:00, 2:05, 4:35 and 8:35), before
// the user is told.
const FallbackAfter = 10 * time.Minute

// NoticeAgain is how long a notice to the user stands: the next one of the same agent, for another of its
// deliveries, waits until then, or until the agent has received what the last was of. One notice says
// that an agent's mail waits, however many messages do.
const NoticeAgain = 30 * time.Minute

// FallbackOutcome is what a job came to.
type FallbackOutcome string

// The outcomes that a host reports of a job an earlier daemon leased it.
const (
	FallbackDelivered    FallbackOutcome = "delivered"      // in the agent's input and sent
	FallbackTypedNotSent FallbackOutcome = "typed_not_sent" // in its input, waiting on the user's Enter
	FallbackUnknown      FallbackOutcome = "unknown"        // nobody can tell, or nobody can deliver it: the user gets the text

	// FallbackUserTold is the daemon's own, never a host's: the mail waits for an agent that reads it
	// itself, and the user is told so. Nothing was typed.
	FallbackUserTold FallbackOutcome = "user_told"
)

// fallbackBatch bounds one pass of expire's fallback read, as expireBatch does its others.
const fallbackBatch = expireBatch

// fallBackDue makes the job of every delivery FallbackDue answers, one notice a recipient: expire's
// third pass. A recipient just told of has no other due (FallbackDue), so a full batch of one
// recipient's mail ends the loop at the next read.
func (m *Manager) fallBackDue(tx Tx) error {
	now := tx.Now()
	unreachable := now.Add(-fallbackUnreachable).UnixNano()
	unanswered := now.Add(-FallbackAfter).UnixNano()
	noticed := now.Add(-NoticeAgain).UnixNano()
	for {
		due, err := tx.FallbackDue(unreachable, unanswered, noticed, fallbackBatch)
		if err != nil {
			return err
		}
		told := map[string]bool{}
		for _, d := range due {
			if told[d.Recipient] {
				continue
			}
			notice, _, err := m.fallBack(tx, d)
			if err != nil {
				return err
			}
			told[d.Recipient] = notice
		}
		if len(due) < fallbackBatch {
			return nil
		}
	}
}

// fallBack makes d's job, ended, and tells the feed. For a recipient that reads its own mail it is a
// notice, and d stays queued, received as any other (notice is true). None is made while another stands
// (NoticeAgain), or for a session still in its CLI's startup (crew.StartsWithItsEndpoint) or ended. For
// any other recipient, d is withdrawn in the same write, and the user has its text. Only a delivery still
// queued and never leased falls back: received is true, and nothing changes, when the recipient leased or
// acked it first. A delivery that has its job already keeps the one.
func (m *Manager) fallBack(tx Tx, d Delivery) (notice, received bool, err error) {
	cur, ok, err := tx.DeliveryOf(d.Message, d.Recipient)
	if err != nil || !ok {
		return false, false, err
	}
	if cur.State != Queued || cur.Attempts != 0 {
		return false, cur.State == Leased || cur.State == Acked, nil
	}
	p, ok, err := tx.Profile(cur.Recipient)
	if err != nil || !ok {
		return false, false, err
	}
	notice = crew.ReadsItsMail(p.Kind)
	old, had, err := tx.FallbackOf(cur.ID)
	if err != nil || had && !old.Void() {
		return notice, false, err
	}
	now := tx.Now().UnixNano()
	if notice {
		if wanted, err := noticeWanted(tx, p, now); err != nil || !wanted {
			return true, false, err
		}
	} else {
		cur.State, cur.DoneAt, cur.Why = Withdrawn, &now, WhyFallback
		if err := tx.PutDelivery(cur); err != nil {
			return false, false, err
		}
	}
	if had { // a delivery has one job: a void one's place is taken, under an id its host never saw
		if err := tx.DropFallbackJob(old.ID); err != nil {
			return false, false, err
		}
	}
	j := FallbackJob{ID: m.newID(), Delivery: cur.ID, Message: cur.Message, Recipient: cur.Recipient,
		Host: p.Scope, State: JobDone, Outcome: FallbackUserTold, Created: now, DoneAt: &now}
	change := ChangeFallback
	if !notice {
		j.State, j.Outcome, change = JobUnknown, FallbackUnknown, ChangeFallbackUnknown
	}
	if err := tx.PutFallbackJob(j); err != nil {
		return false, false, err
	}
	if !notice {
		if err := m.settleIfDrained(tx, cur.Recipient); err != nil {
			return false, false, err
		}
	}
	return notice, false, tx.AddInboxChange(change, j.ID)
}

// noticeWanted is whether the user is to be told at now that p's agent has mail waiting: no notice
// stands, and the agent has a live session past its CLI's startup.
func noticeWanted(tx Tx, p crew.Profile, now int64) (bool, error) {
	end, open, has, err := tx.NoticeStands(p.ID)
	if err != nil || open || has && end > now-int64(NoticeAgain) {
		return false, err
	}
	s, live, err := tx.LiveSession(p.ID)
	if err != nil || !live || !crew.StartsWithItsEndpoint(p.Kind) {
		return live, err
	}
	_, started, err := tx.Endpoint(s.ID)
	return started, err
}

// endNotice ends the notice j as void: it stands no longer. The feed hears of one that waited for its
// host, as an earlier daemon made them; a host that holds it finds its lease lost.
func endNotice(tx Tx, j FallbackJob) error {
	waiting := j.DoneAt == nil
	if waiting {
		at := tx.Now().UnixNano()
		j.DoneAt = &at
	}
	j.State, j.Outcome, j.Lease, j.LeaseUntil = JobDone, "", "", nil
	if err := tx.PutFallbackJob(j); err != nil || !waiting {
		return err
	}
	return tx.AddInboxChange(ChangeFallbackDone, j.ID)
}

// endUnknown ends j, whose delivery an earlier daemon withdrew for a host to type: the feed gives the user
// its text.
func endUnknown(tx Tx, j FallbackJob) error {
	at := tx.Now().UnixNano()
	j.State, j.Outcome, j.DoneAt, j.Lease, j.LeaseUntil = JobUnknown, FallbackUnknown, &at, "", nil
	if err := tx.PutFallbackJob(j); err != nil {
		return err
	}
	return tx.AddInboxChange(ChangeFallbackUnknown, j.ID)
}

// endNoticeOf ends delivery d's notice, if it has one: d waits still, and its recipient's session has
// ended, or d moved to another recipient. The user was told of that session's; the next one's wait is
// told anew.
func endNoticeOf(tx Tx, d Delivery) error {
	j, ok, err := tx.FallbackOf(d.ID)
	if err != nil || !ok || j.Void() {
		return err
	}
	return endNotice(tx, j)
}

// jobText is the message that j carries, its delivery withdrawn for it (FallbackText); "" for a notice,
// whose mail its agent receives itself.
func jobText(tx Tx, j FallbackJob, from string, msg Message) (string, error) {
	d, ok, err := tx.DeliveryOf(j.Message, j.Recipient)
	if err != nil || !carried(d, ok) {
		return "", err
	}
	return FallbackText(from, msg), nil
}

// settleIfDrained settles recipient's wake (crew's Settled: what was pending, not its failures)
// when it has nothing queued left, so no later wake rings for mail that is gone. A leased delivery
// doesn't keep the wake due: its lease lapsing raises pending on its own.
func (m *Manager) settleIfDrained(tx Tx, recipient string) error {
	left, err := tx.Unhandled(recipient)
	if err != nil {
		return err
	}
	for _, d := range left {
		if d.State == Queued {
			return nil
		}
	}
	s, live, err := tx.LiveSession(recipient)
	if err != nil || !live {
		return err
	}
	return m.crew.Settled(tx, s.ID)
}

// nextDeadline is when mail next changes by time alone: the store's deadlines (leases, expiry)
// and the next delivery to fall back.
func (m *Manager) nextDeadline(tx Tx) (int64, bool, error) {
	at, has, err := tx.NextDeadline()
	if err != nil {
		return 0, false, err
	}
	fb, ok, err := tx.NextFallbackAt(int64(fallbackUnreachable), int64(FallbackAfter), int64(NoticeAgain))
	if err != nil || !ok {
		return at, has, err
	}
	if !has || fb < at {
		return fb, true, nil
	}
	return at, has, nil
}

// leftBatch bounds one read of endLeft's.
const leftBatch = 8

// Fallbacks is mail.fallbacks (docs/decisions/crew.md#the-fallback-exactly-once): it records that the
// host holding scope at epoch takes part, without which its agents' mail never falls back, ends what an
// earlier daemon left for it, and answers at wait (at most crew.MaxWait). It gives the host nothing to do:
// there is nothing a host types.
func (m *Manager) Fallbacks(ctx context.Context, scope, run string, epoch int64, wait time.Duration) error {
	wait = min(max(wait, 0), crew.MaxWait)
	heard, stop := m.crew.Watch()
	defer stop()
	// NOTE: timed by the caller's long-poll: a mail's deadline, a lapsing lease of an earlier daemon's or
	// ctx ends the wait sooner.
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		next := time.Duration(-1)
		err := m.store.Write(ctx, func(tx Tx) error {
			next = -1
			if err := m.crew.GuardHost(tx, scope, run, epoch); err != nil {
				return err
			}
			if err := tx.TakeFallbacks(scope, epoch); err != nil {
				return err
			}
			if err := m.endLeft(tx, scope); err != nil {
				return err
			}
			if err := m.expire(tx); err != nil {
				return err
			}
			now := tx.Now().UnixNano()
			at, has, err := m.nextDeadline(tx)
			if err != nil {
				return err
			}
			if lapse, ok, err := tx.NextFallbackLease(scope); err != nil {
				return err
			} else if ok && (!has || lapse < at) {
				at, has = lapse, true
			}
			if has {
				next = max(time.Duration(at-now), 0)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if timedOut, err := crew.WaitFor(ctx, heard, deadline.C, next); err != nil || timedOut {
			return err
		}
	}
}

// endLeft ends the jobs that an earlier daemon left for scope's host to type, open or their lease lapsed:
// a notice as void, so that the user is told in its place; a message, whose delivery is withdrawn, as
// unknown, so that the user has its text.
func (m *Manager) endLeft(tx Tx, scope string) error {
	for {
		jobs, err := tx.FallbackOffers(scope, tx.Now().UnixNano(), leftBatch)
		if err != nil || len(jobs) == 0 {
			return err
		}
		for _, j := range jobs {
			d, ok, err := tx.DeliveryOf(j.Message, j.Recipient)
			if err != nil {
				return err
			}
			end := endNotice
			if carried(d, ok) {
				end = endUnknown
			}
			if err := end(tx, j); err != nil {
				return err
			}
		}
	}
}

// carried is whether d, as the store has it (ok), was withdrawn for its job, which carries its message.
func carried(d Delivery, ok bool) bool {
	return ok && d.State == Withdrawn && d.Why == WhyFallback
}

// FallbackDone is mail.fallback_done: the host that an earlier daemon leased job reports its outcome,
// once. A replay of the same lease's report answers ok; a report under a lease the host no longer holds
// is ErrLeaseLost. An unknown outcome tells the human, with the message's text to send by hand.
func (m *Manager) FallbackDone(ctx context.Context, scope, run string, epoch int64, job, lease string, outcome FallbackOutcome) error {
	switch outcome {
	case FallbackDelivered, FallbackTypedNotSent, FallbackUnknown:
	default:
		return fmt.Errorf("%w: outcome %q", ErrInvalid, outcome)
	}
	return m.store.Write(ctx, func(tx Tx) error {
		if err := m.crew.GuardHost(tx, scope, run, epoch); err != nil {
			return err
		}
		j, ok, err := tx.FallbackJob(job)
		if err != nil {
			return err
		}
		if !ok || j.Host != scope {
			return fmt.Errorf("%w: no job %q of this host", ErrInvalid, job)
		}
		if j.Lease != lease {
			return ErrLeaseLost
		}
		if j.State != JobLeased { // done or unknown under this lease: the replay of a report
			return nil
		}
		now := tx.Now().UnixNano()
		j.State, j.DoneAt, j.Outcome, j.LeaseUntil = JobDone, &now, outcome, nil
		if outcome == FallbackUnknown {
			j.State = JobUnknown
		}
		if err := tx.PutFallbackJob(j); err != nil {
			return err
		}
		if j.State == JobUnknown {
			return tx.AddInboxChange(ChangeFallbackUnknown, j.ID)
		}
		return tx.AddInboxChange(ChangeFallbackDone, j.ID)
	})
}

// FallbackText is what the user is given to send by hand to a recipient that can't read its own mail: who sent
// it, and how to answer, since a withdrawn delivery takes no mail.reply. Its frame stays short
// (docs/decisions/crew.md#the-fallback-exactly-once): the message is the rest.
func FallbackText(from string, msg Message) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Mail from %s (by your host: the crew couldn't deliver it). Answer with autodoc mail send %s.\n", from, from)
	if msg.Subject != "" {
		b.WriteString(msg.Subject + "\n")
	}
	b.WriteString(msg.Body)
	return b.String()
}

// ErrNoJob is a fallback job the daemon has no row of.
var ErrNoJob = errs.Sentinel(errs.ErrInvalidArgument, "mail: no such fallback job")

// FallbackView is one fallback job as the human's feed shows it: whose mail it is, from whom, the
// text its host delivers ("" for a notice), and whether that host holds its scope now.
type FallbackView struct {
	Job                         FallbackJob
	Codename, Scope, From, Text string
	Subject                     string
	HostPresent                 bool
}

// Fallback is the job id, as the human's feed reads it (inbox.fallback): a window shows a job whose
// host is away as waiting for it, and the text of one whose outcome is unknown.
func (m *Manager) Fallback(ctx context.Context, id string) (FallbackView, error) {
	var v FallbackView
	err := m.store.Read(ctx, func(tx Tx) error {
		j, ok, err := tx.FallbackJob(id)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: %q", ErrNoJob, id)
		}
		msg, _, err := tx.Message(j.Message)
		if err != nil {
			return err
		}
		p, _, err := tx.Profile(j.Recipient)
		if err != nil {
			return err
		}
		from, err := fromAddress(tx, p.Scope, msg.Sender)
		if err != nil {
			return err
		}
		text, err := jobText(tx, j, from, msg)
		if err != nil {
			return err
		}
		h, held, err := tx.Host(j.Host)
		if err != nil {
			return err
		}
		v = FallbackView{Job: j, Codename: p.Codename, Scope: p.Scope, From: from, Subject: msg.Subject,
			Text: text, HostPresent: held && m.crew.HostPresent(h, tx.Now())}
		return nil
	})
	return v, err
}
