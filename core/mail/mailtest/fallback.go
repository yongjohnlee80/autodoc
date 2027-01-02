package mailtest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/crew/crewtest"
	"github.com/yongjohnlee80/autodoc/core/mail"
)

// The fallback's cells (docs/decisions/crew.md#the-fallback-exactly-once). fbRig is a window's
// scope autodoc:w held by host-run, with gold, a session of kind, and its credential.
type fbRig struct {
	t          *testing.T
	kind       string
	ctx        context.Context
	clock      *crewtest.Clock
	st         Stores
	mm         *mail.Manager
	cm         *crew.Manager
	bell       *fireWaker
	sched      *crew.Scheduler
	run        string
	epoch      int64
	session    string
	credential string
	keys       int
	seen       map[string]bool // the jobs that notices has answered
}

// newFallbackRig is the rig with gold a codex session: a kind whose mail falls back whether or not
// it ever registered its endpoint (newClaudeFallbackRig's doesn't before it has one).
func newFallbackRig(t *testing.T, h Harness) *fbRig { return newKindFallbackRig(t, h, crew.KindCodex) }

// newClaudeFallbackRig is the rig with gold a claude session: its endpoint registers from Claude
// Code's SessionStart hook, only once it is past its own startup (its folder-trust question).
func newClaudeFallbackRig(t *testing.T, h Harness) *fbRig {
	return newKindFallbackRig(t, h, crew.KindClaude)
}

func newKindFallbackRig(t *testing.T, h Harness, kind string, opts ...crew.Option) *fbRig {
	r := &fbRig{t: t, kind: kind, ctx: context.Background(), clock: crewtest.NewClock(), run: "host-run", bell: &fireWaker{}}
	r.st = h.New(t, r.clock.Now)
	port := &lazyCrew{}
	r.mm = mail.New(r.st.Mail, port)
	r.cm = crew.New(r.st.Crew, append([]crew.Option{crew.WithSessionEnder(r.mm)}, opts...)...)
	port.m = r.cm
	if err := r.mm.EnsureReserved(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.sched = r.cm.NewScheduler("daemon-run", map[string]crew.Waker{kind: r.bell})
	var err error
	if r.epoch, err = r.cm.Claim(r.ctx, "autodoc:w", r.run, ""); err != nil {
		t.Fatal(err)
	}
	secret := strings.Repeat("s", 40)
	reg, err := r.cm.Register(r.ctx, crew.Registration{Scope: "autodoc:w", Run: r.run, Epoch: r.epoch, Codename: "gold",
		Kind: kind, Workspace: "w", Instance: "i1", Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	r.session, r.credential = reg.Session, reg.Session+"."+secret
	return r
}

// fallbackWindow is how long a delivery to a reachable live session waits to be received before it
// falls back (mail.FallbackAfter), counted from the later of its message's creation and that
// session's start.
const fallbackWindow = mail.FallbackAfter

// restart registers gold again in the same epoch, as its host does when the agent's process was
// lost: its old session is superseded and the new one is gold's live session from now.
func (r *fbRig) restart(instance string) {
	r.t.Helper()
	secret := strings.Repeat("r", 40)
	reg, err := r.cm.Register(r.ctx, crew.Registration{Scope: "autodoc:w", Run: r.run, Epoch: r.epoch, Codename: "gold",
		Kind: r.kind, Workspace: "w", Instance: instance, Secret: secret})
	if err != nil {
		r.t.Fatal(err)
	}
	r.session, r.credential = reg.Session, reg.Session+"."+secret
}

// look is one pass of the wake scheduler, its calls answered.
func (r *fbRig) look() {
	r.t.Helper()
	r.sched.Look(r.ctx)
	r.sched.Wait()
}

// reachable gives gold's session its endpoint's first generation, registered now: woken, not
// unreachable.
func (r *fbRig) reachable() {
	r.t.Helper()
	now := r.clock.Now().UnixNano()
	r.putEndpoint(crew.Endpoint{Session: r.session, Generation: 1, Kind: r.kind, Registered: now, First: now})
}

// reregistered is gold's endpoint registered again now (a resume, a compaction): its generation one
// higher, its first registration kept, as crew.endpoint keeps it.
func (r *fbRig) reregistered() {
	r.t.Helper()
	var e crew.Endpoint
	if err := r.st.Crew.Write(r.ctx, func(tx crew.Tx) error {
		var err error
		e, _, err = tx.Endpoint(r.session)
		return err
	}); err != nil {
		r.t.Fatal(err)
	}
	e.Generation, e.Registered = e.Generation+1, r.clock.Now().UnixNano()
	r.putEndpoint(e)
}

func (r *fbRig) putEndpoint(e crew.Endpoint) {
	r.t.Helper()
	if err := r.st.Crew.Write(r.ctx, func(tx crew.Tx) error { return tx.PutEndpoint(e) }); err != nil {
		r.t.Fatal(err)
	}
}

// send queues one message from the user to gold, never fired.
func (r *fbRig) send() mail.Delivery {
	r.t.Helper()
	r.keys++
	sent, err := r.mm.SendAsUser(r.ctx, "autodoc:w", r.run, r.epoch, mail.Send{To: []string{"gold"}, Body: "b",
		Key: "k" + string(rune('a'+r.keys))})
	if err != nil || len(sent.Deliveries) != 1 {
		r.t.Fatalf("the send: %+v %v", sent, err)
	}
	return sent.Deliveries[0]
}

// poll is the host's mail.fallbacks, answering at once: it takes part, and is given nothing to type.
func (r *fbRig) poll() {
	r.t.Helper()
	if err := r.mm.Fallbacks(r.ctx, "autodoc:w", r.run, r.epoch, 0); err != nil {
		r.t.Fatal(err)
	}
}

// notices is what the user was told since the last ask, once the host has polled.
func (r *fbRig) notices() (out []mail.FallbackJob) {
	r.t.Helper()
	r.poll()
	if r.seen == nil {
		r.seen = map[string]bool{}
	}
	for _, j := range r.st.Inspect.Jobs() {
		if !r.seen[j.ID] && (j.State == mail.JobOpen || j.State == mail.JobLeased) {
			r.t.Fatalf("%+v is a host's to type: nothing may be", j)
		}
		if !r.seen[j.ID] && (j.Outcome == mail.FallbackUserTold || j.Outcome == mail.FallbackUnknown) {
			r.seen[j.ID], out = true, append(out, j)
		}
	}
	return out
}

// sweep is the scheduler's expire, with no host polling.
func (r *fbRig) sweep() {
	r.t.Helper()
	if err := r.st.Crew.Write(r.ctx, func(tx crew.Tx) error { return r.mm.Expire(tx) }); err != nil {
		r.t.Fatal(err)
	}
}

func (r *fbRig) delivery(id string) mail.Delivery {
	r.t.Helper()
	for _, d := range r.st.Inspect.Deliveries() {
		if d.ID == id {
			return d
		}
	}
	r.t.Fatalf("no delivery %s", id)
	return mail.Delivery{}
}

func (r *fbRig) told(kind string) int {
	n := 0
	for _, c := range r.st.Inspect.Changes() {
		if c.Kind == kind {
			n++
		}
	}
	return n
}

// A delivery falls back at 30 s after its send when its recipient's session is unreachable (no
// endpoint), not a nanosecond before; one whose session is reachable, at fallbackWindow (10 min),
// not when its first ring goes unanswered (2 min). Falling back tells the user once, offers its host
// nothing, and leaves the delivery queued: the agent's receive has it.
func testAFallbackIsDueAtItsBoundaries(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	r.poll() // the host takes fallbacks
	d := r.send()
	r.clock.Advance(30*time.Second - time.Nanosecond)
	if got := r.notices(); len(got) != 0 || r.delivery(d.ID).State != mail.Queued {
		t.Fatalf("unreachable, at 30 s less 1 ns: %+v, the delivery %+v; want nothing yet", got, r.delivery(d.ID))
	}
	r.clock.Advance(time.Nanosecond)
	got := r.notices()
	if len(got) != 1 || got[0].Delivery != d.ID || got[0].DoneAt == nil || *got[0].DoneAt != r.clock.Now().UnixNano() {
		t.Fatalf("unreachable, at 30 s: %+v, want the user's one notice, done", got)
	}
	if w := r.delivery(d.ID); w.State != mail.Queued || w.Why != "" || w.Attempts != 0 {
		t.Fatalf("the delivery noticed: %+v, want it queued as it was", w)
	}
	if r.told(mail.ChangeFallback) != 1 {
		t.Fatalf("the user was told %d times, want once", r.told(mail.ChangeFallback))
	}
	r.receives(d.ID)

	r.reachable()
	d2 := r.send()
	r.clock.Advance(crew.WakeUnanswered)
	if got := r.notices(); len(got) != 0 || r.delivery(d2.ID).State != mail.Queued {
		t.Fatalf("reachable, at 2 min (its first ring unanswered): %+v; want nothing yet", got)
	}
	r.clock.Advance(fallbackWindow - crew.WakeUnanswered - time.Nanosecond)
	if got := r.notices(); len(got) != 0 || r.delivery(d2.ID).State != mail.Queued {
		t.Fatalf("reachable, at 10 min less 1 ns: %+v; want nothing yet", got)
	}
	r.clock.Advance(time.Nanosecond)
	if got := r.notices(); len(got) != 1 || got[0].Delivery != d2.ID {
		t.Fatalf("reachable, at 10 min: %+v, want its notice", got)
	}
}

// A reachable agent that accepts its notices but doesn't receive (busy mid-turn) is rung again after
// each unanswered 2-min wait, backing off as a failed wake does (5 s, 30 s, 2 min): at 0:00, 2:05,
// 4:35 and 8:35, four rings before its mail falls back at 10:00. Fewer than crew.UnreachableAfter
// failures by then, so the 30 s path never takes it first.
func testABusyAgentIsRungFourTimesBeforeItsMailFallsBack(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	r.reachable()
	r.poll()
	d := r.send()
	steps := []struct {
		after time.Duration
		rings int
	}{{0, 1}, {2 * time.Minute, 1}, {5 * time.Second, 2}, {2 * time.Minute, 2}, {30 * time.Second, 3},
		{2 * time.Minute, 3}, {2 * time.Minute, 4}}
	at := time.Duration(0)
	for _, st := range steps {
		r.clock.Advance(st.after)
		at += st.after
		r.look()
		if got := r.bell.answer(nil); got != st.rings {
			t.Fatalf("at %v: rung %d times, want %d", at, got, st.rings)
		}
		if jobs := r.st.Inspect.Jobs(); len(jobs) != 0 || r.delivery(d.ID).State != mail.Queued {
			t.Fatalf("at %v: jobs %+v, the delivery %+v; want it queued, no job", at, jobs, r.delivery(d.ID))
		}
	}
	r.clock.Advance(fallbackWindow - at - time.Nanosecond)
	if got := r.notices(); len(got) != 0 {
		t.Fatalf("at 10 min less 1 ns, after four rings: %+v; want nothing yet", got)
	}
	r.clock.Advance(time.Nanosecond)
	if got := r.notices(); len(got) != 1 || got[0].Delivery != d.ID {
		t.Fatalf("at 10 min: %+v, want its notice", got)
	}
}

// A message that waited across its recipient's restart gets the whole window in the new session:
// the deadline counts from the later of the message's creation and the recipient's live session's
// start (the profile has one live session: registering again supersedes the old). Unreachable, 30 s
// from the new session's start; reachable, fallbackWindow from it.
func testAFallbackCountsFromTheRecipientsSessionStart(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	r.poll()
	d := r.send()
	r.clock.Advance(20 * time.Second)
	r.restart("i2") // no endpoint yet: unreachable
	restarted := r.clock.Now()
	r.clock.Advance(10 * time.Second) // 30 s after the send
	if got := r.notices(); len(got) != 0 || r.delivery(d.ID).State != mail.Queued {
		t.Fatalf("unreachable, 30 s after the send but 10 s into the new session: %+v; want nothing yet", got)
	}
	r.clock.Advance(restarted.Add(30*time.Second - time.Nanosecond).Sub(r.clock.Now()))
	if got := r.notices(); len(got) != 0 {
		t.Fatalf("unreachable, 30 s less 1 ns into the new session: %+v; want nothing yet", got)
	}
	r.clock.Advance(time.Nanosecond)
	if got := r.notices(); len(got) != 1 || got[0].Delivery != d.ID {
		t.Fatalf("unreachable, 30 s into the new session: %+v, want its notice", got)
	}

	r2 := newFallbackRig(t, h)
	r2.reachable()
	r2.poll()
	d2 := r2.send()
	r2.clock.Advance(9 * time.Minute)
	r2.restart("i2")
	r2.reachable()
	restarted = r2.clock.Now()
	r2.clock.Advance(time.Minute) // 10 min after the send
	if got := r2.notices(); len(got) != 0 || r2.delivery(d2.ID).State != mail.Queued {
		t.Fatalf("reachable, 10 min after the send but 1 min into the new session: %+v; want nothing yet", got)
	}
	r2.clock.Advance(restarted.Add(fallbackWindow - time.Nanosecond).Sub(r2.clock.Now()))
	if got := r2.notices(); len(got) != 0 {
		t.Fatalf("reachable, 10 min less 1 ns into the new session: %+v; want nothing yet", got)
	}
	r2.clock.Advance(time.Nanosecond)
	if got := r2.notices(); len(got) != 1 || got[0].Delivery != d2.ID {
		t.Fatalf("reachable, 10 min into the new session: %+v, want its notice", got)
	}
}

// The scheduler's next deadline for a message that waited across a restart is the new session's
// start plus the window, never the message's creation plus it: an earlier answer has the timer wake,
// find nothing due, and ask again for the same instant (a spin).
func testTheNextFallbackIsTheSessionsStartPlusTheWindow(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	r.reachable()
	r.poll()
	r.send()
	r.clock.Advance(9 * time.Minute)
	r.restart("i2")
	r.reachable()
	want := r.clock.Now().Add(fallbackWindow).UnixNano()
	next := func() int64 {
		t.Helper()
		var at int64
		var has bool
		if err := r.st.Crew.Write(r.ctx, func(tx crew.Tx) error {
			var err error
			at, has, err = r.mm.NextDeadline(tx)
			return err
		}); err != nil || !has {
			t.Fatalf("the next deadline: %d %v %v", at, has, err)
		}
		return at
	}
	if at := next(); at != want {
		t.Fatalf("the next deadline: %d, want the new session's start + 10 min (%d), %v early", at, want, time.Duration(want-at))
	}
	r.clock.Advance(time.Minute) // the old answer (the send + 10 min) has passed: nothing is due, and the answer stays
	r.sweep()
	if at := next(); at != want || len(r.st.Inspect.Jobs()) != 0 {
		t.Fatalf("past the send + 10 min: next %d (want %d), jobs %+v", at, want, r.st.Inspect.Jobs())
	}
}

// An endpoint registered again (a resume, a compaction, a refresh) moves no fallback window: a
// Codex session's mail still falls back fallbackWindow from its send, its endpoint refreshed at 9
// min; a Claude's, fallbackWindow from its first endpoint, whatever generation came later. Both
// stores' due and next deadline say the same.
func testARegisteredAgainEndpointMovesNoFallbackWindow(t *testing.T, h Harness) {
	for _, c := range []struct {
		name   string
		rig    func(*testing.T, Harness) *fbRig
		before time.Duration // from the send to the endpoint's first registration
	}{{"codex", newFallbackRig, 0}, {"claude", newClaudeFallbackRig, 3 * time.Minute}} {
		r := c.rig(t, h)
		r.poll()
		d := r.send()
		r.clock.Advance(c.before)
		r.reachable()
		opened := r.clock.Now()
		r.clock.Advance(9 * time.Minute)
		r.reregistered()
		if at, has := r.nextDeadline(); !has || at != opened.Add(fallbackWindow).UnixNano() {
			t.Fatalf("%s: the next deadline %v after its window opened (has %v), want %v", c.name, time.Duration(at-opened.UnixNano()), has, fallbackWindow)
		}
		r.clock.Advance(opened.Add(fallbackWindow - time.Nanosecond).Sub(r.clock.Now()))
		if got := r.notices(); len(got) != 0 || r.delivery(d.ID).State != mail.Queued {
			t.Fatalf("%s: 10 min less 1 ns after its window opened: %+v; want nothing yet", c.name, got)
		}
		r.clock.Advance(time.Nanosecond)
		if got := r.notices(); len(got) != 1 || got[0].Delivery != d.ID {
			t.Fatalf("%s: 10 min after its window opened, its endpoint registered again at 9: %+v, want its notice", c.name, got)
		}
	}
}

// Only a kind that starts with its endpoint (Claude) has its window open at its endpoint's first
// registration: a Codex session whose endpoint first registers 3 min after the send falls back
// fallbackWindow from the send, as before, in both stores' due and next deadline.
func testAnotherKindsFirstEndpointOpensNoWindow(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	r.poll()
	sent := r.clock.Now()
	d := r.send()
	r.clock.Advance(3 * time.Minute)
	r.reachable()
	if at, has := r.nextDeadline(); !has || at != sent.Add(fallbackWindow).UnixNano() {
		t.Fatalf("the next deadline %v after the send (has %v), want %v", time.Duration(at-sent.UnixNano()), has, fallbackWindow)
	}
	r.clock.Advance(sent.Add(fallbackWindow - time.Nanosecond).Sub(r.clock.Now()))
	if got := r.notices(); len(got) != 0 || r.delivery(d.ID).State != mail.Queued {
		t.Fatalf("10 min less 1 ns after the send: %+v; want nothing yet", got)
	}
	r.clock.Advance(time.Nanosecond)
	if got := r.notices(); len(got) != 1 || got[0].Delivery != d.ID {
		t.Fatalf("10 min after the send, its endpoint first registered at 3: %+v, want its notice", got)
	}
}

// nextDeadline is mail's next deadline, and whether it has one.
func (r *fbRig) nextDeadline() (int64, bool) {
	r.t.Helper()
	var at int64
	var has bool
	if err := r.st.Crew.Write(r.ctx, func(tx crew.Tx) error {
		var err error
		at, has, err = r.mm.NextDeadline(tx)
		return err
	}); err != nil {
		r.t.Fatal(err)
	}
	return at, has
}

// A Claude session that never registered its endpoint never got past its own startup: Claude Code
// runs the SessionStart hook that registers it only once its folder-trust question is answered Yes,
// and the question's default is "No, exit". Its mail never falls back (a host typing into it would
// answer the question), unreachable as it is, however long it waits: it stays queued, the user is
// told of no job, and no deadline is set for it. Once the session starts, its first receive gets
// the mail: nothing is lost.
func testAClaudeThatNeverStartedKeepsItsMailQueued(t *testing.T, h Harness) {
	r := newClaudeFallbackRig(t, h)
	r.poll()
	d := r.send()
	for _, wait := range []time.Duration{30 * time.Second, fallbackWindow, time.Hour} {
		r.clock.Advance(wait)
		r.sweep()
		if got := r.notices(); len(got) != 0 || r.delivery(d.ID).State != mail.Queued || r.told(mail.ChangeFallback) != 0 {
			t.Fatalf("a Claude never started, %v on: offered %+v, the delivery %+v, told %d; want it queued, no job",
				wait, got, r.delivery(d.ID), r.told(mail.ChangeFallback))
		}
	}
	if at, has := r.nextDeadline(); has && at <= r.clock.Now().Add(fallbackWindow).UnixNano() {
		t.Fatalf("the next deadline %v from now, want none for a Claude never started", time.Duration(at-r.clock.Now().UnixNano()))
	}
	r.reachable() // its SessionStart hook ran: past its startup
	if got, err := r.mm.Receive(r.ctx, r.credential); err != nil || len(got.Items) != 1 || got.Items[0].Delivery.ID != d.ID {
		t.Fatalf("its first receive once started: %+v %v, want the queued delivery", got, err)
	}
	if jobs := r.st.Inspect.Jobs(); len(jobs) != 0 {
		t.Fatalf("jobs %+v, want none", jobs)
	}
}

// An agent its OS can't wake (crew.SocketWakes false: a Claude on Windows) registers no wake: the
// endpoint its SessionStart hook sends is refused, saying the agent's mail waits, and the
// addressbook says it has no wake on this OS. Its mail waits, queued, never falling back to a host
// typing into it, however long; its next receive gets it: nothing is lost.
func testMailWaitsForAnAgentItsOSCantWake(t *testing.T, h Harness) {
	r := newKindFallbackRig(t, h, crew.KindClaude, crew.WithSocketWakes(false))
	r.poll()
	d := r.send()
	loc := `{"socket":"/run/user/1000/cc-socks/g.sock","pid":7,"start":"b:n:7:1","session":"c"}`
	if _, err := r.cm.SetEndpoint(r.ctx, r.credential, crew.KindClaude, loc); !errors.Is(err, crew.ErrBadEndpoint) || !strings.Contains(err.Error(), "mail waits") {
		t.Fatalf("its endpoint: %v; want ErrBadEndpoint saying its mail waits", err)
	}
	l, err := r.cm.List(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(l, func(e crew.Entry) bool { return e.Codename == "gold" })
	if i < 0 || l[i].Reachable || l[i].Why != crew.WhyNoWakeHere {
		t.Fatalf("the addressbook: %+v; want gold unreachable, why %s", l, crew.WhyNoWakeHere)
	}
	for _, wait := range []time.Duration{30 * time.Second, fallbackWindow, time.Hour} {
		r.clock.Advance(wait)
		r.sweep()
		if got := r.notices(); len(got) != 0 || r.delivery(d.ID).State != mail.Queued || r.told(mail.ChangeFallback) != 0 {
			t.Fatalf("%v on: offered %+v, the delivery %+v, told %d; want it queued, no job", wait, got, r.delivery(d.ID), r.told(mail.ChangeFallback))
		}
	}
	if got, err := r.mm.Receive(r.ctx, r.credential); err != nil || len(got.Items) != 1 || got.Items[0].Delivery.ID != d.ID {
		t.Fatalf("its receive: %+v %v, want the waiting delivery", got, err)
	}
}

// A Claude session's fallback window opens when it starts (its endpoint registers), when that is
// after the message's creation and the session's registration: a message that waited out its
// startup gets the whole window to be received, not a fallback at once. Reachable, fallbackWindow
// from then; unreachable once started (crew.UnreachableAfter failed wakes), 30 s from then. The
// next deadline says the same.
func testAClaudesFallbackWindowOpensWhenItStarts(t *testing.T, h Harness) {
	r := newClaudeFallbackRig(t, h)
	r.poll()
	d := r.send()
	r.clock.Advance(15 * time.Minute) // its folder-trust question waits for the user
	r.reachable()
	started := r.clock.Now()
	if at, has := r.nextDeadline(); !has || at != started.Add(fallbackWindow).UnixNano() {
		t.Fatalf("the next deadline: %v from its start (has %v), want the window, %v", time.Duration(at-started.UnixNano()), has, fallbackWindow)
	}
	r.clock.Advance(fallbackWindow - time.Nanosecond)
	if got := r.notices(); len(got) != 0 || r.delivery(d.ID).State != mail.Queued {
		t.Fatalf("started, 10 min less 1 ns on: %+v; want nothing yet", got)
	}
	r.clock.Advance(time.Nanosecond)
	if got := r.notices(); len(got) != 1 || got[0].Delivery != d.ID {
		t.Fatalf("started, 10 min on: %+v, want its notice", got)
	}

	r2 := newClaudeFallbackRig(t, h)
	r2.poll()
	d2 := r2.send()
	r2.clock.Advance(15 * time.Minute)
	r2.reachable()
	if err := r2.st.Crew.Write(r2.ctx, func(tx crew.Tx) error {
		return tx.PutWake(crew.Wake{Session: r2.session, State: crew.WakeIdle, Failures: crew.UnreachableAfter})
	}); err != nil {
		t.Fatal(err)
	}
	started = r2.clock.Now()
	r2.clock.Advance(30*time.Second - time.Nanosecond)
	if got := r2.notices(); len(got) != 0 || r2.delivery(d2.ID).State != mail.Queued {
		t.Fatalf("started but unreachable, 30 s less 1 ns on: %+v; want nothing yet", got)
	}
	r2.clock.Advance(time.Nanosecond)
	if got := r2.notices(); len(got) != 1 || got[0].Delivery != d2.ID {
		t.Fatalf("started but unreachable, 30 s on (%v after its start): %+v, want its notice", r2.clock.Now().Sub(started), got)
	}
}

// An agent busy for 3 min (a fake clock, no sleep) still gets its mail by mail.receive: no job.
func testAThreeMinuteGapEndsInAReceiveNotAFallback(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	r.reachable()
	r.poll()
	d := r.send()
	r.clock.Advance(3 * time.Minute)
	if got := r.notices(); len(got) != 0 {
		t.Fatalf("3 min busy: %+v, want no job", got)
	}
	if got, err := r.mm.Receive(r.ctx, r.credential); err != nil || len(got.Items) != 1 || got.Items[0].Delivery.ID != d.ID {
		t.Fatalf("the receive after 3 min: %+v %v, want the delivery", got, err)
	}
	if jobs := r.st.Inspect.Jobs(); len(jobs) != 0 {
		t.Fatalf("jobs %+v, want none", jobs)
	}
}

// A host that never polled for fallbacks keeps its agents' mail queued, woken as before, and
// received in the end; one that polled has it fall back; one restarted into a new epoch that hasn't
// polled yet keeps it queued again.
func testAHostTakesFallbacksOnlyOnceItPollsInItsEpoch(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	d := r.send()
	r.clock.Advance(3 * time.Minute)
	r.sweep()
	if len(r.st.Inspect.Jobs()) != 0 || r.delivery(d.ID).State != mail.Queued {
		t.Fatalf("a host that never polled: jobs %+v, the delivery %+v; want it queued", r.st.Inspect.Jobs(), r.delivery(d.ID))
	}
	if got, err := r.mm.Receive(r.ctx, r.credential); err != nil || len(got.Items) != 1 || got.Items[0].Delivery.ID != d.ID {
		t.Fatalf("gold's receive: %+v %v, want the queued delivery", got, err)
	}

	r.poll()
	d2 := r.send()
	r.clock.Advance(3 * time.Minute)
	r.sweep()
	if jobs := r.st.Inspect.Jobs(); len(jobs) != 1 || jobs[0].Delivery != d2.ID {
		t.Fatalf("a host that polled: %+v, want the delivery's job", jobs)
	}

	// the takeover ends the old epoch's sessions: gold registers again under the new one, so its
	// mail has a live recipient, and only the host's part in fallbacks decides
	epoch, err := r.cm.Takeover(r.ctx, "autodoc:w", "host-run-2", "")
	if err != nil || epoch == r.epoch {
		t.Fatalf("the takeover: %d %v", epoch, err)
	}
	if _, err := r.cm.Register(r.ctx, crew.Registration{Scope: "autodoc:w", Run: "host-run-2", Epoch: epoch, Codename: "gold",
		Kind: r.kind, Workspace: "w", Instance: "i2", Secret: strings.Repeat("t", 40)}); err != nil {
		t.Fatal(err)
	}
	d3 := r.send2(epoch)
	r.clock.Advance(3 * time.Minute)
	r.sweep()
	if jobs := r.st.Inspect.Jobs(); len(jobs) != 1 || r.delivery(d3.ID).State != mail.Queued {
		t.Fatalf("a new epoch not polled yet: jobs %+v, the delivery %+v; want it queued", jobs, r.delivery(d3.ID))
	}
}

// send2 is send from the host that took the scope over, at epoch.
func (r *fbRig) send2(epoch int64) mail.Delivery {
	r.t.Helper()
	sent, err := r.mm.SendAsUser(r.ctx, "autodoc:w", "host-run-2", epoch, mail.Send{To: []string{"gold"}, Body: "b", Key: "k-takeover"})
	if err != nil || len(sent.Deliveries) != 1 {
		r.t.Fatalf("the send: %+v %v", sent, err)
	}
	return sent.Deliveries[0]
}

// A receive and a fallback at the same instant: an agent that reads its own mail has the delivery
// whichever came first, the user at most a notice of it; of one that can't, either it or the user has it.
func testAReceiveRacingAFallbackLeavesOneOutcome(t *testing.T, h Harness) {
	for i := range 16 {
		reads := i%2 == 0
		kind := crew.KindCodex
		if !reads {
			kind = kindWithNoMail
		}
		r := newKindFallbackRig(t, h, kind)
		r.poll()
		d := r.send()
		r.clock.Advance(30 * time.Second)
		var wg sync.WaitGroup
		var got mail.Received
		var rerr, ferr error
		wg.Add(2)
		go func() { defer wg.Done(); got, rerr = r.mm.Receive(r.ctx, r.credential) }()
		go func() { defer wg.Done(); ferr = r.mm.Fallbacks(r.ctx, "autodoc:w", r.run, r.epoch, 0) }()
		wg.Wait()
		if rerr != nil || ferr != nil {
			t.Fatal(rerr, ferr)
		}
		told := r.notices()
		if reads {
			if len(got.Items) != 1 || got.Items[0].Delivery.ID != d.ID || len(told) > 1 {
				t.Fatalf("the race: received %+v, told of %+v; want the delivery received (%s)", got.Items, told, d.ID)
			}
			continue
		}
		if len(got.Items)+len(told) != 1 {
			t.Fatalf("the race: received %+v, told of %+v; want exactly one of them (delivery %s)", got.Items, told, d.ID)
		}
	}
}

// A delivery the agent ever leased never falls back, even after its lease lapsed (it may have read
// it); an ended recipient's mail waits for its next session, never falling back.
func testALeasedOrEndedRecipientsMailNeverFallsBack(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	r.poll()
	d := r.send()
	if got, err := r.mm.Receive(r.ctx, r.credential); err != nil || len(got.Items) != 1 {
		t.Fatalf("gold's receive: %+v %v", got, err)
	}
	r.clock.Advance(mail.LeaseFor + 3*time.Minute)
	if got := r.notices(); len(got) != 0 || r.delivery(d.ID).State != mail.Queued || r.delivery(d.ID).Attempts != 1 {
		t.Fatalf("leased, then lapsed: %+v, the delivery %+v; want it queued again, never a job", got, r.delivery(d.ID))
	}

	r2 := newFallbackRig(t, h)
	r2.poll()
	d2 := r2.send()
	if err := r2.cm.Exit(r2.ctx, "autodoc:w", r2.run, r2.epoch, r2.session, crew.EndedExit); err != nil {
		t.Fatal(err)
	}
	r2.clock.Advance(3 * time.Minute)
	if got := r2.notices(); len(got) != 0 || r2.delivery(d2.ID).State != mail.Queued {
		t.Fatalf("an ended recipient: %+v, the delivery %+v; want it waiting", got, r2.delivery(d2.ID))
	}
}

// withdrawn queues a message to gold and withdraws it, as an earlier daemon did for a host to type it.
func (r *fbRig) withdrawn() mail.Delivery {
	r.t.Helper()
	d, now := r.send(), r.clock.Now().UnixNano()
	d.State, d.Why, d.DoneAt = mail.Withdrawn, mail.WhyFallback, &now
	r.put(d)
	return d
}

// A job that an earlier daemon leased to its host is the host's until the lease lapses: its report is
// taken once, under that lease alone, a replay answering as the first did, and an unknown one gives the
// user the text. Lapsed, it isn't offered again: the user has the text, and a report finds the lease lost.
func testAnEarlierDaemonsLeaseIsReportedOnce(t *testing.T, h Harness) {
	r := newKindFallbackRig(t, h, kindWithNoMail)
	done := func(job, lease string, o mail.FallbackOutcome) error {
		return r.mm.FallbackDone(r.ctx, "autodoc:w", r.run, r.epoch, job, lease, o)
	}
	until := r.clock.Now().Add(time.Minute).UnixNano()
	for _, id := range []string{"typed", "unsure", "late"} {
		r.left(r.withdrawn(), id, &until)
	}
	r.poll()
	if err := done("typed", "another", mail.FallbackDelivered); !errors.Is(err, mail.ErrLeaseLost) {
		t.Fatalf("a report under another lease: %v, want lease lost", err)
	}
	for range 2 {
		if err := done("typed", "l-typed", mail.FallbackDelivered); err != nil {
			t.Fatalf("the report, and its replay: %v", err)
		}
	}
	if err := done("unsure", "l-unsure", mail.FallbackUnknown); err != nil || r.told(mail.ChangeFallbackUnknown) != 1 || r.told(mail.ChangeFallbackDone) != 1 {
		t.Fatalf("an unknown outcome: %v, told %d; want the user told", err, r.told(mail.ChangeFallbackUnknown))
	}
	if err := done("no-such-job", "l", mail.FallbackDelivered); !errors.Is(err, mail.ErrInvalid) {
		t.Fatalf("a report of no job of this host's: %v, want invalid", err)
	}
	if err := r.mm.FallbackDone(r.ctx, "autodoc:w", "another-run", r.epoch, "late", "l-late", mail.FallbackDelivered); !errors.Is(err, crew.ErrStaleEpoch) {
		t.Fatalf("a report of a host that doesn't hold the scope: %v, want a stale epoch", err)
	}
	if err := r.mm.Fallbacks(r.ctx, "autodoc:w", "another-run", r.epoch, 0); !errors.Is(err, crew.ErrStaleEpoch) {
		t.Fatalf("a host that doesn't hold the scope takes part: %v, want a stale epoch", err)
	}
	for _, o := range []mail.FallbackOutcome{"maybe", mail.FallbackUserTold} {
		if err := done("late", "l-late", o); !errors.Is(err, mail.ErrInvalid) {
			t.Fatalf("%q, an outcome no host reports: %v, want invalid", o, err)
		}
	}
	r.clock.Advance(time.Minute)
	r.poll()
	if err := done("late", "l-late", mail.FallbackDelivered); !errors.Is(err, mail.ErrLeaseLost) || r.told(mail.ChangeFallbackUnknown) != 2 {
		t.Fatalf("a lapsed lease: the report %v, told %d; want it lost, the text the user's", err, r.told(mail.ChangeFallbackUnknown))
	}
}

// The user's send to fire that didn't ring an agent that can't read its mail leaves nothing: it is
// withdrawn, whether or not the host takes part, so the window has the text and the daemon none; its replay
// says so again. One the agent received while its doorbell was failing stands: received, never a job.
func testTheUsersUnrungSendIsTheWindowsAgain(t *testing.T, h Harness) {
	for _, takes := range []bool{false, true} {
		r := newKindFallbackRig(t, h, kindWithNoMail)
		r.reachable()
		if takes {
			r.poll()
		}
		r.bell.answer(errors.New("the socket refused"))
		for _, which := range []string{"the send", "its replay"} {
			sent, err := r.mm.SendAsUser(r.ctx, "autodoc:w", r.run, r.epoch, mail.Send{To: []string{"gold"}, Body: "b", Key: "kf", Fire: true})
			if !errors.Is(err, mail.ErrUnreachable) || errors.Is(err, mail.ErrHandedOver) || len(sent.Deliveries) != 1 {
				t.Fatalf("taking part %v: %s: %+v %v, want plain unreachable", takes, which, sent, err)
			}
			if d := r.delivery(sent.Deliveries[0].ID); d.State != mail.Withdrawn || d.Why != mail.WhyWithdrawn || len(r.st.Inspect.Jobs()) != 0 {
				t.Fatalf("taking part %v: %s: %+v, jobs %+v; want it withdrawn, no job", takes, which, d, r.st.Inspect.Jobs())
			}
		}
	}

	r2 := newKindFallbackRig(t, h, kindWithNoMail)
	r2.reachable()
	r2.poll()
	r2.bell.mu.Lock()
	r2.bell.err = errors.New("the socket refused")
	r2.bell.during = func() { _, _ = r2.mm.Receive(r2.ctx, r2.credential) }
	r2.bell.mu.Unlock()
	sent, err := r2.mm.SendAsUser(r2.ctx, "autodoc:w", r2.run, r2.epoch, mail.Send{To: []string{"gold"}, Body: "b2", Key: "kg", Fire: true})
	if err != nil || len(r2.st.Inspect.Jobs()) != 0 || r2.delivery(sent.Deliveries[0].ID).State != mail.Leased || r2.bell.answer(errors.New("x")) != 1 {
		t.Fatalf("a send received while its doorbell failed: %v, jobs %+v, the delivery %+v; want it standing, received, no job",
			err, r2.st.Inspect.Jobs(), r2.delivery(sent.Deliveries[0].ID))
	}
}

// The feed reads a job (inbox.fallback): whose mail it is, from whom, its text and state, and
// whether its host holds its scope; once its host's lease lapses, the host is away. A delivered
// job reads done and journals fallback_done; a job the daemon has no row of is ErrNoJob.
func testTheFeedReadsAJobAndItsHost(t *testing.T, h Harness) {
	r := newKindFallbackRig(t, h, kindWithNoMail, crew.WithStarted(crewtest.NewClock().Now())) // older than a lease by the end
	until := r.clock.Now().Add(time.Hour).UnixNano()
	r.left(r.withdrawn(), "j", &until)
	v, err := r.mm.Fallback(r.ctx, "j")
	if err != nil || v.Job.State != mail.JobLeased || v.Codename != "gold" || v.Scope != "autodoc:w" || v.From != "user" ||
		v.Text != mail.FallbackText("user", mail.Message{Body: "b"}) || !v.HostPresent {
		t.Fatalf("a leased job, its host renewing: %+v %v", v, err)
	}
	r.clock.Advance(2 * time.Minute) // the host's lease (90 s) lapses unrenewed
	if v, err := r.mm.Fallback(r.ctx, "j"); err != nil || v.HostPresent {
		t.Fatalf("a leased job, its host away: %+v %v, want the host away", v, err)
	}
	if _, err := r.cm.Claim(r.ctx, "autodoc:w", r.run, ""); err != nil { // the same run reattaches: renewed
		t.Fatal(err)
	}
	if err := r.mm.FallbackDone(r.ctx, "autodoc:w", r.run, r.epoch, "j", "l-j", mail.FallbackDelivered); err != nil {
		t.Fatal(err)
	}
	if v, err := r.mm.Fallback(r.ctx, "j"); err != nil || v.Job.State != mail.JobDone || !v.HostPresent ||
		r.told(mail.ChangeFallbackDone) != 1 {
		t.Fatalf("a delivered job: %+v %v, told %d; want done, its host present, fallback_done journaled once", v, err, r.told(mail.ChangeFallbackDone))
	}
	if _, err := r.mm.Fallback(r.ctx, "no-such-job"); !errors.Is(err, mail.ErrNoJob) {
		t.Fatalf("no such job: %v, want ErrNoJob", err)
	}
}

// kindWithNoMail is a kind the crew gives no way to read its mail: a host's own generic agent.
const kindWithNoMail = "generic"

// receives is gold's receive, which must answer exactly the deliveries ids, in order.
func (r *fbRig) receives(ids ...string) {
	r.t.Helper()
	got, err := r.mm.Receive(r.ctx, r.credential)
	if err != nil {
		r.t.Fatal(err)
	}
	var have []string
	for _, it := range got.Items {
		have = append(have, it.Delivery.ID)
	}
	if !slices.Equal(have, ids) {
		r.t.Fatalf("gold received %v, want %v", have, ids)
	}
}

// Nothing is ever offered to a host for an agent that reads its own mail, whatever its kind: what is
// typed there may land in a question it is showing. The user is told once, however many messages wait,
// of the agent, the sender and no text to type; every message is still there to receive.
func testNothingIsOfferedForAnAgentThatReadsItsMail(t *testing.T, h Harness) {
	for _, kind := range []string{crew.KindClaude, crew.KindCodex, crew.KindAgy, crew.KindOpenCode, crew.KindJunie} {
		r := newKindFallbackRig(t, h, kind)
		r.reachable()
		r.poll()
		a, b, c := r.send(), r.send(), r.send()
		r.clock.Advance(fallbackWindow)
		got := r.notices()
		if len(got) != 1 || got[0].Delivery != a.ID || got[0].State != mail.JobDone || got[0].Lease != "" || got[0].Tries != 0 {
			t.Fatalf("%s: three messages due: %+v, want the user told once, of the first", kind, got)
		}
		v, err := r.mm.Fallback(r.ctx, got[0].ID)
		if err != nil || v.Job.Outcome != mail.FallbackUserTold || v.Codename != "gold" || v.From != "user" || v.Text != "" {
			t.Fatalf("%s: what the feed reads: %+v %v, want gold's wait for the user's mail, and no text to type", kind, v, err)
		}
		r.clock.Advance(time.Minute)
		if again := r.notices(); len(again) != 0 || r.told(mail.ChangeFallback) != 1 || r.told(mail.ChangeFallbackDone) != 0 {
			t.Fatalf("%s: a minute on: %+v, told %d; want no second notice", kind, again, r.told(mail.ChangeFallback))
		}
		r.receives(a.ID, b.ID, c.ID)
	}
}

// A notice stands until the agent received what it told of, or for mail.NoticeAgain: then the user is
// told of the next message waiting, and the scheduler's deadline is that instant, no earlier. Received,
// it stands no longer: the next message's notice is due at its own time.
func testANoticeStandsUntilItsMailIsReceived(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	r.poll()
	a, b := r.send(), r.send()
	r.clock.Advance(30 * time.Second)
	first := r.notices()
	if len(first) != 1 || first[0].Delivery != a.ID {
		t.Fatalf("told of %+v, want a", first)
	}
	told := r.clock.Now()
	if at, has := r.nextDeadline(); !has || at != told.Add(mail.NoticeAgain).UnixNano() {
		t.Fatalf("the next deadline %v after the notice (has %v), want %v", time.Duration(at-told.UnixNano()), has, mail.NoticeAgain)
	}
	r.clock.Advance(mail.NoticeAgain - time.Nanosecond)
	if got := r.notices(); len(got) != 0 {
		t.Fatalf("NoticeAgain less 1 ns on: told of %+v, want nothing yet", got)
	}
	r.clock.Advance(time.Nanosecond)
	second := r.notices()
	if len(second) != 1 || second[0].Delivery != b.ID {
		t.Fatalf("NoticeAgain on, still not received: told of %+v, want b", second)
	}
	r.receives(a.ID, b.ID)
	c := r.send()
	r.clock.Advance(30 * time.Second)
	if got := r.notices(); len(got) != 1 || got[0].Delivery != c.ID {
		t.Fatalf("after the receive, a new message due: told of %+v, want it at once", got)
	}
}

// left puts j into the store as an earlier daemon left it: d's job for its host to type.
func (r *fbRig) left(d mail.Delivery, id string, lease *int64) {
	r.t.Helper()
	j := mail.FallbackJob{ID: id, Delivery: d.ID, Message: d.Message, Recipient: d.Recipient, Host: "autodoc:w",
		State: mail.JobOpen, Created: r.clock.Now().UnixNano()}
	if lease != nil {
		j.State, j.Lease, j.LeaseUntil, j.Tries = mail.JobLeased, "l-"+id, lease, 1
	}
	if err := r.st.Mail.Write(r.ctx, func(tx mail.Tx) error { return tx.PutFallbackJob(j) }); err != nil {
		r.t.Fatal(err)
	}
}

func (r *fbRig) put(d mail.Delivery) {
	r.t.Helper()
	if err := r.st.Mail.Write(r.ctx, func(tx mail.Tx) error { return tx.PutDelivery(d) }); err != nil {
		r.t.Fatal(err)
	}
}

// What an earlier daemon made for a host to type into an agent that reads its own mail is never offered
// by this one, open or its lease lapsed. A notice ends, more than one batch of them in one ask, and the
// user is told instead of mail that still waits. A message whose delivery was withdrawn for its host goes
// to the user, with its text.
func testWhatAnEarlierDaemonLeftIsNotTyped(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	const rounds = 10
	var waiting []string
	for i := range rounds {
		d := r.send()
		lapsed := r.clock.Now().UnixNano()
		r.left(d, fmt.Sprintf("old-%d", i), map[bool]*int64{true: &lapsed}[i%2 == 0])
		if i < rounds-1 { // received meanwhile, and handled
			now := r.clock.Now().UnixNano()
			d.State, d.Attempts, d.DoneAt = mail.Acked, 1, &now
			r.put(d)
			continue
		}
		waiting = append(waiting, d.ID)
	}
	r.clock.Advance(fallbackWindow)
	r.poll() // one ask ends them all; what waits is due from then on
	got := r.notices()
	if len(got) != 1 || got[0].Delivery != waiting[0] || r.told(mail.ChangeFallbackDone) != rounds || r.told(mail.ChangeFallback) != 1 {
		t.Fatalf("told of %+v, the end of %d told; want the one that waits, and the end of all %d", got, r.told(mail.ChangeFallbackDone), rounds)
	}
	for _, j := range r.st.Inspect.Jobs() {
		if j.State != mail.JobDone || j.DoneAt == nil || j.Lease != "" || j.ID != got[0].ID && j.Outcome != "" {
			t.Fatalf("a job of the earlier daemon's: %+v, want it done, no outcome of a host's", j)
		}
	}
	r.receives(waiting...)

	r2 := newFallbackRig(t, h)
	d, now := r2.send(), r2.clock.Now().UnixNano()
	d.State, d.Why, d.DoneAt = mail.Withdrawn, mail.WhyFallback, &now
	r2.put(d)
	r2.left(d, "old", nil)
	if got := r2.notices(); len(got) != 1 || got[0].ID != "old" || r2.told(mail.ChangeFallbackUnknown) != 1 {
		t.Fatalf("a message withdrawn for its host: told of %+v, %d unknown; want it the user's", got, r2.told(mail.ChangeFallbackUnknown))
	}
	v, err := r2.mm.Fallback(r2.ctx, "old")
	if err != nil || v.Job.State != mail.JobUnknown || v.Job.DoneAt == nil || v.Text != mail.FallbackText("user", mail.Message{Body: "b"}) {
		t.Fatalf("what the feed reads of it: %+v %v, want its text", v, err)
	}
}

// A job that ended in a way this build has no name for, as a later one may write, is one that ended: it
// is offered to nobody, and as a notice it stands.
func testAnOutcomeOfALaterBuildIsAnEnd(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	r.poll()
	d, now := r.send(), r.clock.Now().UnixNano()
	r.send()
	j := mail.FallbackJob{ID: "later", Delivery: d.ID, Message: d.Message, Recipient: d.Recipient, Host: "autodoc:w",
		State: mail.JobDone, Created: now, DoneAt: &now, Outcome: "of a later build"}
	if err := r.st.Mail.Write(r.ctx, func(tx mail.Tx) error { return tx.PutFallbackJob(j) }); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(mail.NoticeAgain - time.Nanosecond)
	if got := r.notices(); len(got) != 0 {
		t.Fatalf("told of %+v while the later build's notice stands, want nothing", got)
	}
	if v, err := r.mm.Fallback(r.ctx, "later"); err != nil || v.Job.Outcome != j.Outcome || v.Job.State != mail.JobDone {
		t.Fatalf("what the feed reads of it: %+v %v, want it as it is", v, err)
	}
	r.clock.Advance(time.Nanosecond)
	if got := r.notices(); len(got) != 1 {
		t.Fatalf("NoticeAgain on: told of %+v, want the next", got)
	}
}

// Mail for an agent that the crew gives no way to read it is the user's, each message with its text, for
// nobody else can deliver it: withdrawn as it falls back, and no receive has it after.
func testMailThatCantBeReceivedIsTheUsers(t *testing.T, h Harness) {
	r := newKindFallbackRig(t, h, kindWithNoMail)
	r.poll()
	a, _ := r.send(), r.send()
	r.clock.Advance(30 * time.Second)
	got := r.notices()
	if len(got) != 2 || got[0].Delivery == got[1].Delivery || r.told(mail.ChangeFallbackUnknown) != 2 || r.told(mail.ChangeFallback) != 0 {
		t.Fatalf("told of %+v, want both messages", got)
	}
	for _, j := range got {
		v, err := r.mm.Fallback(r.ctx, j.ID)
		if d := r.delivery(j.Delivery); err != nil || j.State != mail.JobUnknown || j.DoneAt == nil || d.State != mail.Withdrawn || d.Why != mail.WhyFallback ||
			v.Text != mail.FallbackText("user", mail.Message{Body: "b"}) {
			t.Fatalf("the job %+v, its delivery %+v, what the feed reads %+v %v; want it withdrawn, its message the text", j, d, v, err)
		}
	}
	// its show of one, by its delivery id (never leased, so no lease): it has ended
	if _, err := r.mm.Show(r.ctx, r.credential, a.ID, ""); !errors.Is(err, mail.ErrEnded) {
		t.Fatalf("a show of the delivery withdrawn: %v, want ended", err)
	}
	r.receives()
}

// The user's send to fire that didn't ring waits for an agent that reads its own mail: queued, the
// answer handed over (the window types nothing), its replay too, whether or not its host takes jobs
// yet and whether or not it has a way to be woken. It makes no job and no notice: the user is told once,
// for two such sends, when they have waited as long as any mail. With no live session nothing is stored,
// and the window has the text.
func testAReadersUnrungSendWaitsForIt(t *testing.T, h Harness) {
	fire := func(r *fbRig, key string) mail.Sent {
		t.Helper()
		p := mail.Send{To: []string{"gold"}, Body: "body " + key, Key: key, Fire: true}
		sent, err := r.mm.SendAsUser(r.ctx, "autodoc:w", r.run, r.epoch, p)
		if !errors.Is(err, mail.ErrHandedOver) || len(sent.Deliveries) != 1 {
			t.Fatalf("%s: an unrung send %s: %+v %v, want handed over", r.kind, key, sent, err)
		}
		if _, err := r.mm.SendAsUser(r.ctx, "autodoc:w", r.run, r.epoch, p); !errors.Is(err, mail.ErrHandedOver) {
			t.Fatalf("%s: its replay: %v, want handed over again", r.kind, err)
		}
		if d := r.delivery(sent.Deliveries[0].ID); d.State != mail.Queued || d.Attempts != 0 {
			t.Fatalf("%s: the unrung send %s: %+v, want it queued", r.kind, key, d)
		}
		return sent
	}
	for _, rung := range []bool{false, true} { // no way to wake it, or a doorbell that fails
		for _, takes := range []bool{false, true} {
			r := newFallbackRig(t, h)
			if rung {
				r.reachable()
				r.bell.answer(errors.New("the socket refused"))
			}
			if takes {
				r.poll()
			}
			a, b := fire(r, "a"), fire(r, "b")
			if jobs := r.st.Inspect.Jobs(); len(jobs) != 0 {
				t.Fatalf("a doorbell %v, a host taking jobs %v: %+v for two sends, want them waiting, no job", rung, takes, jobs)
			}
			r.poll() // its host asks, if it hadn't
			r.clock.Advance(map[bool]time.Duration{false: 30 * time.Second, true: fallbackWindow}[rung])
			if got := r.notices(); len(got) != 1 || got[0].Delivery != a.Deliveries[0].ID {
				t.Fatalf("a doorbell %v, a host taking jobs %v: told of %+v, want the first, once", rung, takes, got)
			}
			r.receives(a.Deliveries[0].ID, b.Deliveries[0].ID)
		}
	}

	r := newClaudeFallbackRig(t, h) // no endpoint: it may be showing its folder-trust question
	r.poll()
	d := fire(r, "a")
	if jobs := r.st.Inspect.Jobs(); len(jobs) != 0 {
		t.Fatalf("a Claude still starting: jobs %+v, want none", jobs)
	}
	r.reachable()
	r.receives(d.Deliveries[0].ID)

	if err := r.cm.Exit(r.ctx, "autodoc:w", r.run, r.epoch, r.session, crew.EndedExit); err != nil {
		t.Fatal(err)
	}
	stored := len(r.st.Inspect.Messages())
	_, err := r.mm.SendAsUser(r.ctx, "autodoc:w", r.run, r.epoch, mail.Send{To: []string{"gold"}, Body: "x", Key: "gone", Fire: true})
	if !errors.Is(err, mail.ErrUnreachable) || errors.Is(err, mail.ErrHandedOver) || len(r.st.Inspect.Messages()) != stored {
		t.Fatalf("a send to fire with no live session: %v, %d stored, want unreachable and none", err, len(r.st.Inspect.Messages())-stored)
	}
}

// exit is gold's session ending, its process gone.
func (r *fbRig) exit() {
	r.t.Helper()
	if err := r.cm.Exit(r.ctx, "autodoc:w", r.run, r.epoch, r.session, crew.EndedExit); err != nil {
		r.t.Fatal(err)
	}
}

// A send to fire already stored for an agent that reads its own mail stays queued when the agent
// exits while its doorbell fails, whether or not its host takes jobs: handed over, its replay after
// the exit too, no notice made for a session that is gone, and the next session receives it. One
// bound to that session failed with it: nothing is left, so the answer is a plain unreachable.
func testAnAdmittedSendOutlivesItsRecipientsSession(t *testing.T, h Harness) {
	for _, takes := range []bool{false, true} {
		for _, bound := range []bool{false, true} {
			r := newFallbackRig(t, h)
			r.reachable()
			if takes {
				r.poll()
			}
			to := "gold"
			if bound {
				to = "session:" + r.session
			}
			var once sync.Once
			r.bell.mu.Lock()
			r.bell.err = errors.New("the socket refused")
			r.bell.during = func() { once.Do(r.exit) }
			r.bell.mu.Unlock()
			p := mail.Send{To: []string{to}, Body: "b", Key: "k", Fire: true}
			for _, which := range []string{"the send", "its replay"} {
				sent, err := r.mm.SendAsUser(r.ctx, "autodoc:w", r.run, r.epoch, p)
				if !errors.Is(err, mail.ErrUnreachable) || errors.Is(err, mail.ErrHandedOver) == bound || len(sent.Deliveries) != 1 {
					t.Fatalf("jobs taken %v, bound to the session %v: %s: %+v %v; want handed over %v", takes, bound, which, sent, err, !bound)
				}
				d := r.delivery(sent.Deliveries[0].ID)
				if want := map[bool]string{false: mail.Queued, true: mail.Failed}[bound]; d.State != want {
					t.Fatalf("jobs taken %v, bound to the session %v: %s's delivery %+v, want it %s", takes, bound, which, d, want)
				}
			}
			if jobs := r.st.Inspect.Jobs(); len(jobs) != 0 {
				t.Fatalf("jobs taken %v: a notice for a session that is gone: %+v", takes, jobs)
			}
			r.restart("i2")
			got, err := r.mm.Receive(r.ctx, r.credential)
			if err != nil || len(got.Items) != map[bool]int{false: 1, true: 0}[bound] {
				t.Fatalf("jobs taken %v, bound to the session %v: the next session received %+v %v", takes, bound, got.Items, err)
			}
		}
	}
}

// A notice is one session's. The user's, or one that an earlier daemon left open or a host holds, ends
// with the session: a host's late report finds its lease lost, and the user is told anew of the same
// mail's wait for the next session, in its own time, by a job of a new id.
func testANoticeEndsWithItsSession(t *testing.T, h Harness) {
	for _, stage := range []string{"told", "left open", "left taken"} {
		r := newFallbackRig(t, h)
		r.poll()
		d := r.send()
		old, ends := "old", 1
		switch stage {
		case "told":
			r.clock.Advance(30 * time.Second)
			got := r.notices()
			if len(got) != 1 {
				t.Fatalf("told of %+v, want the message", got)
			}
			old, ends = got[0].ID, 0 // it had ended as it was made
		case "left open":
			r.left(d, old, nil)
		case "left taken":
			until := r.clock.Now().Add(time.Hour).UnixNano()
			r.left(d, old, &until)
		}
		r.exit()
		r.clock.Advance(2 * time.Minute)
		if err := r.cm.Renew(r.ctx, "autodoc:w", r.run, r.epoch); err != nil {
			t.Fatal(err)
		}
		if got := r.notices(); len(got) != 0 || r.told(mail.ChangeFallbackDone) != ends || r.told(mail.ChangeFallbackUnknown) != 0 {
			t.Fatalf("%s, its session gone: told of %+v, its end told %d times; want nothing, and %d", stage, got, r.told(mail.ChangeFallbackDone), ends)
		}
		if stage == "left taken" {
			if err := r.mm.FallbackDone(r.ctx, "autodoc:w", r.run, r.epoch, old, "l-"+old, mail.FallbackUnknown); !errors.Is(err, mail.ErrLeaseLost) {
				t.Fatalf("a report after the session's end: %v, want lease lost", err)
			}
		}
		r.restart("i2")
		r.clock.Advance(30*time.Second - time.Nanosecond)
		if got := r.notices(); len(got) != 0 {
			t.Fatalf("%s: 30 s less 1 ns into the next session: %+v, want nothing yet", stage, got)
		}
		r.clock.Advance(time.Nanosecond)
		got := r.notices()
		if len(got) != 1 || got[0].Delivery != d.ID || got[0].ID == old {
			t.Fatalf("%s: 30 s into the next session: %+v, want a notice of a new id (the old %s)", stage, got, old)
		}
		if jobs := r.st.Inspect.Jobs(); len(jobs) != 1 {
			t.Fatalf("%s: %d jobs for one delivery, want one", stage, len(jobs))
		}
		r.receives(d.ID)
	}
}

// Mail that moves to another agent (an adoption) leaves its notice behind: the old one's is over, so it
// doesn't stand in the way of the new one's, and the user is told that the new one has it waiting.
func testANoticeDoesNotFollowItsMailToAnotherAgent(t *testing.T, h Harness) {
	r := newFallbackRig(t, h)
	secret := strings.Repeat("z", 40)
	zed, err := r.cm.Register(r.ctx, crew.Registration{Scope: "autodoc:w", Run: r.run, Epoch: r.epoch, Codename: "zed",
		Kind: r.kind, Workspace: "w", Instance: "z1", Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	r.poll()
	d := r.send()
	r.clock.Advance(30 * time.Second)
	if got := r.notices(); len(got) != 1 {
		t.Fatalf("told of %+v, want gold's", got)
	}
	from := r.delivery(d.ID).Recipient
	if err := r.st.Crew.Write(r.ctx, func(tx crew.Tx) error { return r.mm.MergeDeliveries(tx, from, zed.Profile) }); err != nil {
		t.Fatal(err)
	}
	if got := r.delivery(d.ID); got.Recipient != zed.Profile || got.State != mail.Queued {
		t.Fatalf("the mail moved: %+v, want it queued for zed", got)
	}
	got := r.notices()
	if len(got) != 1 || got[0].Delivery != d.ID || got[0].Recipient != zed.Profile {
		t.Fatalf("told of %+v, want zed's wait for it", got)
	}
	if in, err := r.mm.Receive(r.ctx, zed.Session+"."+secret); err != nil || len(in.Items) != 1 || in.Items[0].Delivery.ID != d.ID {
		t.Fatalf("zed's receive: %+v %v, want the mail", in.Items, err)
	}
}

// A send to fire whose mail moves to another agent (an adoption) while its doorbell fails is handed
// over: it waits there, or is merged into the copy that agent had. The window never sends it again.
func testASendAdoptedWhileItRingsIsHandedOver(t *testing.T, h Harness) {
	for i := range 8 {
		had, takes, kind := i&1 != 0, i&2 != 0, crew.KindCodex
		if i&4 != 0 {
			kind = kindWithNoMail // an adoption goes by the codename, not the kind
		}
		r := newFallbackRig(t, h)
		r.reachable()
		if takes {
			r.poll()
		}
		zed, err := r.cm.Register(r.ctx, crew.Registration{Scope: "autodoc:w", Run: r.run, Epoch: r.epoch, Codename: "zed",
			Kind: kind, Workspace: "w", Instance: "z1", Secret: strings.Repeat("z", 40)})
		if err != nil {
			t.Fatal(err)
		}
		var moved error
		r.bell.mu.Lock()
		r.bell.err = errors.New("the socket refused")
		r.bell.during = func() {
			stored := r.st.Inspect.Deliveries() // before the write: it takes the store's lock
			moved = r.st.Mail.Write(r.ctx, func(tx mail.Tx) error {
				var from string
				for _, d := range stored {
					from = d.Recipient
					if had { // zed has a copy of its own
						d.ID, d.Recipient, d.Seq = "zeds-own", zed.Profile, 1
						if err := tx.PutDelivery(d); err != nil {
							return err
						}
					}
				}
				return r.mm.MergeDeliveries(tx, from, zed.Profile)
			})
		}
		r.bell.mu.Unlock()
		p := mail.Send{To: []string{"gold"}, Body: "b", Key: "k", Fire: true}
		sent, err := r.mm.SendAsUser(r.ctx, "autodoc:w", r.run, r.epoch, p)
		if moved != nil || !errors.Is(err, mail.ErrHandedOver) || len(sent.Deliveries) != 1 {
			t.Fatalf("adopted by a %s while it rang (a copy there %v, jobs taken %v): %+v %v (the move: %v), want handed over", kind, had, takes, sent, err, moved)
		}
		want := map[bool]string{false: mail.Queued, true: mail.Merged}[had]
		if d := r.delivery(sent.Deliveries[0].ID); d.State != want {
			t.Fatalf("the delivery moved to a %s (a copy there %v, jobs taken %v): %+v, want it %s", kind, had, takes, d, want)
		}
		if jobs := r.st.Inspect.Jobs(); len(jobs) != 0 {
			t.Fatalf("the send made a job for mail that is another agent's now: %+v", jobs)
		}
		if had { // made here alone: a send to fire has one recipient, and so one delivery to replay
			continue
		}
		// its answer lost, the window asks again with the same key: the same answer, the mail still there
		r.bell.mu.Lock()
		r.bell.during = nil
		r.bell.mu.Unlock()
		_, err = r.mm.SendAsUser(r.ctx, "autodoc:w", r.run, r.epoch, p)
		d := r.delivery(sent.Deliveries[0].ID)
		if !errors.Is(err, mail.ErrHandedOver) || d.State != want {
			t.Fatalf("a replay after a %s adopted it (jobs taken %v): %v, the delivery %+v; want handed over, it %s", kind, takes, err, d, want)
		}
	}
}
