package mail

import (
	"fmt"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// The mail module is crew's SessionEnder: the effects of a session's end, an adoption and a discard;
// and the senders its wake notices name.
var (
	_ crew.SessionEnder   = (*Manager)(nil)
	_ crew.WaitingSenders = (*Manager)(nil)
)

// mailTx is tx as the mail module's: the crew module calls these effects inside its own write, on
// the engine's one transaction, which is both. Any other is a wiring fault, answered as an error.
func mailTx(tx crew.Tx) (Tx, error) {
	t, ok := tx.(Tx)
	if !ok {
		return nil, fmt.Errorf("mail: %T is not a mail transaction", tx)
	}
	return t, nil
}

// EndSessionDeliveries is what follows a session's end, in the write that ended it
// (docs/decisions/crew.md#scopes-and-fenced-ownership): every unhandled delivery bound to it fails
// (session_ended), and each sender is told. Its profile's unbound leases lapse as any lease does,
// and go to the profile's next session. The notices typed to s, or waiting to be, end with it.
func (m *Manager) EndSessionDeliveries(ctx crew.Tx, s crew.Session, why string) error {
	tx, err := mailTx(ctx)
	if err != nil {
		return err
	}
	ds, err := tx.BoundTo(s.ID)
	if err != nil {
		return err
	}
	for _, d := range ds {
		d.Lease, d.LeaseUntil = "", nil
		if err := m.end(tx, d, Failed, WhySessionEnded); err != nil {
			return err
		}
	}
	// what still waits, unbound, goes to the profile's next session, which was told of none of it
	left, err := tx.Unhandled(s.Profile)
	if err != nil {
		return err
	}
	for _, d := range left {
		if err := endNoticeOf(tx, d); err != nil {
			return err
		}
	}
	return nil
}

// MergeDeliveries is adoption's mail half for one profile of the scope adopted
// (docs/decisions/crew.md#orphan-scopes-are-offered-to-the-user), in crew's write: from's unhandled
// deliveries move to into, or stay from's when into is "" (the profile moves whole). crew calls it
// after it has made from's forwarding real (from merged into into, or moved), so every notice this
// generates, to from as a sender too, resolves to where from's mail now goes; nothing is generated
// onto a profile about to stop receiving. Session-bound ones fail (session_ended). Where into
// already has the message, from's copy is merged, and a failed copy of into's is reopened, its
// sender told. Every surviving row is normalized: profile-bound, queued, no lease.
func (m *Manager) MergeDeliveries(ctx crew.Tx, from, into string) error {
	tx, err := mailTx(ctx)
	if err != nil {
		return err
	}
	if err := m.expire(tx); err != nil {
		return err
	}
	ds, err := tx.Unhandled(from)
	if err != nil {
		return err
	}
	woke := false
	for _, d := range ds {
		if err := endNoticeOf(tx, d); err != nil { // from's host's to type: into's agent is told anew
			return err
		}
		switch {
		case d.Session != "":
			d.Lease, d.LeaseUntil = "", nil
			err = m.end(tx, d, Failed, WhySessionEnded)
		case into == "":
			err = m.normalize(tx, d, from)
			woke = true
		default:
			woke = true
			err = m.adoptOne(tx, d, into)
		}
		if err != nil {
			return err
		}
	}
	if !woke {
		return nil
	}
	if into == "" {
		into = from
	}
	return m.crew.RaisePending(tx, into)
}

func (m *Manager) adoptOne(tx Tx, d Delivery, into string) error {
	e, ok, err := tx.DeliveryOf(d.Message, into)
	if err != nil {
		return err
	}
	if !ok {
		return m.normalize(tx, d, into)
	}
	if e.State == Failed {
		if err := m.normalize(tx, e, into); err != nil {
			return err
		}
		if err := m.notifySender(tx, e, WhyReopened); err != nil {
			return err
		}
	}
	now := tx.Now().UnixNano()
	d.State, d.Why, d.DoneAt, d.Lease, d.LeaseUntil = Merged, "", &now, "", nil
	return tx.PutDelivery(d)
}

// normalize is the one way a surviving obligation is made receivable again
// (docs/decisions/crew.md#scopes-and-fenced-ownership): bound to no session, queued, no lease or
// end; a row that moves takes the new recipient's next seq. Its attempts carry on, and its
// message's expiry stands.
func (m *Manager) normalize(tx Tx, d Delivery, to string) error {
	if to != d.Recipient {
		seq, err := tx.NextSeq(to)
		if err != nil {
			return err
		}
		d.Recipient, d.Seq = to, seq
	}
	d.Session, d.State, d.Lease, d.LeaseUntil, d.DoneAt, d.Why = "", Queued, "", nil, nil, ""
	return tx.PutDelivery(d)
}

// HasEligible reports whether profile has a delivery a new session of it may receive now: queued
// and unbound. crew.register seeds the session's wake with it
// (docs/decisions/crew.md#sessions-and-the-guard), in its own write. expire runs first in that
// write, as in every write that reads eligibility, so no delivery past its message's expiry is left
// queued to answer for a live one behind it.
func (m *Manager) HasEligible(ctx crew.Tx, profile string) (bool, error) {
	tx, err := mailTx(ctx)
	if err != nil {
		return false, err
	}
	if err := m.expire(tx); err != nil {
		return false, err
	}
	ds, err := tx.Eligible(profile, "", tx.Now().UnixNano(), 1)
	return len(ds) > 0, err
}

// EligibleFor is whether session, a live session of profile, has a delivery it may receive now:
// queued, unexpired, and unbound or bound to it, as mail.receive and mail.wait take them
// (crew.SessionEnder, for crew.wait). expire runs first, as in every write that reads eligibility.
func (m *Manager) EligibleFor(ctx crew.Tx, profile, session string) (bool, error) {
	tx, err := mailTx(ctx)
	if err != nil {
		return false, err
	}
	if err := m.expire(tx); err != nil {
		return false, err
	}
	ds, err := tx.Eligible(profile, session, tx.Now().UnixNano(), 1)
	return len(ds) > 0, err
}

// noticeLook is how many of a session's eligible deliveries its wake notice's senders are read from.
const noticeLook = 64

// WaitingSenders is who s's waiting mail is from, for its wake notice (crew.WaitingSenders): the
// senders of its eligible deliveries, as mail.receive would name each (fromAddress) and its
// profile's kind, in seq order of each one's first, and whether more than noticeLook wait. Read
// only: it runs in the scheduler's read, so mail a lapsed lease would queue again waits for the
// next write's expire, as receive's own does.
func (m *Manager) WaitingSenders(ctx crew.Tx, s crew.Session) ([]crew.Sender, bool, error) {
	tx, err := mailTx(ctx)
	if err != nil {
		return nil, false, err
	}
	scope, err := receiverScope(tx, s)
	if err != nil {
		return nil, false, err
	}
	ds, err := tx.Eligible(s.Profile, s.ID, tx.Now().UnixNano(), noticeLook+1)
	if err != nil {
		return nil, false, err
	}
	more := len(ds) > noticeLook
	if more {
		ds = ds[:noticeLook]
	}
	var out []crew.Sender
	at := map[string]int{} // a sender's index in out
	for _, d := range ds {
		msg, ok, err := tx.Message(d.Message)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return nil, false, fmt.Errorf("mail: delivery %s names no message %s", d.ID, d.Message)
		}
		from, p, err := senderOf(tx, scope, msg.Sender)
		if err != nil {
			return nil, false, err
		}
		if i, seen := at[from]; seen {
			out[i].Count++
			continue
		}
		at[from] = len(out)
		out = append(out, crew.Sender{From: from, Kind: p.Kind, Count: 1})
	}
	return out, more, nil
}

// RungBefore is crew.RungBefore: whether every delivery waiting for s was received before, its lease
// since lapsed (Attempts above 0). False when none waits, and when more than noticeLook wait: the
// rest are not read, so one of them may be fresh, and a ring is a re-ring only when it is known.
func (m *Manager) RungBefore(ctx crew.Tx, s crew.Session) (bool, error) {
	tx, err := mailTx(ctx)
	if err != nil {
		return false, err
	}
	ds, err := tx.Eligible(s.Profile, s.ID, tx.Now().UnixNano(), noticeLook+1)
	if err != nil || len(ds) == 0 || len(ds) > noticeLook {
		return false, err
	}
	for _, d := range ds {
		if d.Attempts == 0 {
			return false, nil
		}
	}
	return true, nil
}

// Expire is mail's time-driven changes, for the wake scheduler's writes (crew.SessionEnder).
func (m *Manager) Expire(ctx crew.Tx) error {
	tx, err := mailTx(ctx)
	if err != nil {
		return err
	}
	return m.expire(tx)
}

// NextDeadline is when mail next changes by time alone, for the scheduler's timer
// (crew.SessionEnder).
func (m *Manager) NextDeadline(ctx crew.Tx) (int64, bool, error) {
	tx, err := mailTx(ctx)
	if err != nil {
		return 0, false, err
	}
	return m.nextDeadline(tx)
}

// UnhandledCount is how many of profile's deliveries are queued or leased, for crew.orphans.
func (m *Manager) UnhandledCount(ctx crew.Tx, profile string) (int, error) {
	tx, err := mailTx(ctx)
	if err != nil {
		return 0, err
	}
	ds, err := tx.Unhandled(profile)
	return len(ds), err
}

// DiscardDeliveries fails every unhandled delivery of profile (discarded), each sender told, in
// crew.discard's write (docs/decisions/crew.md#orphan-scopes-are-offered-to-the-user). crew calls
// it after it has marked the scope gone, so a notice to profile as a sender (a message it sent
// itself) finds no recipient: it fails recipient_gone and shows in the human's history, never
// queued where nothing can receive it.
func (m *Manager) DiscardDeliveries(ctx crew.Tx, profile string) error {
	tx, err := mailTx(ctx)
	if err != nil {
		return err
	}
	ds, err := tx.Unhandled(profile)
	if err != nil {
		return err
	}
	for _, d := range ds {
		d.Lease, d.LeaseUntil = "", nil
		if err := m.end(tx, d, Failed, WhyDiscarded); err != nil {
			return err
		}
	}
	return nil
}
