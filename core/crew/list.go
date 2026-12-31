package crew

import (
	"context"
	"time"
)

// Presences, as crew.list reports them (docs/decisions/crew.md#sessions-and-the-guard).
const (
	PresenceLive         = "live"         // its host renewed within the lease
	PresenceReconnecting = "reconnecting" // the daemon is younger than a lease: hosts are still coming back
	PresenceOffline      = "offline"      // its host's lease lapsed
	PresenceEnded        = "ended"        // no live session
)

// Why a session can't be woken now, as crew.list's why gives it
// (docs/decisions/crew.md#wakers-and-the-wake-scheduler): "" when it can.
const (
	WhyEnded        = "ended"         // no live session
	WhyNoEndpoint   = "no_endpoint"   // live, but it registered no way to wake it (WhyNoWakeHere when its OS has none)
	WhyWakesFailing = "wakes_failing" // unreachable: "wakes_failing: <the last failure's cause>", the cause when known
	WhyBackoffUntil = "backoff_until" // reachable, but its last wake failed: "backoff_until <RFC 3339 time>", the next try
)

// WhyHostGone is why a session whose host is gone can't be woken (hostGone): its process went with
// its host, which is the one that would have said so.
const WhyHostGone = "host_gone"

// KindHost is the kind of a host's own session (Neovim's gateway): it forwards mail for its window
// and takes no replies, so it registers no way to wake it by design. crew.list gives its live session
// why WhyHost, not no_endpoint, which would read as a fault; an agent's addressbook (`crew list`,
// crew_list) leaves it out unless all is asked.
const KindHost = "host"

// WhyHost is why a host's own session can't be woken: it is a host, not an agent (KindHost).
const WhyHost = "host"

// UnreachableAfter is how many consecutive failed wakes make a session unreachable
// (docs/decisions/crew.md#wakers-and-the-wake-scheduler). Mail's fallback reads the same bound
// (docs/decisions/crew.md#the-fallback-exactly-once).
const UnreachableAfter = 5

// Entry is one row of the addressbook.
type Entry struct {
	Codename  string `json:"codename"`
	Scope     string `json:"scope"`
	Kind      string `json:"kind"`
	Presence  string `json:"presence"`
	Reachable bool   `json:"reachable"` // a live session with an endpoint and fewer than 5 failed wakes
	// PromptsReported is a live session whose permission prompts are reported now: Claude's hooks,
	// when its registration said its host wrote them and it has started (its endpoint registered:
	// StartsWithItsEndpoint), or a reporter (OpenCode's plugin, agy's bridge) that said it is alive within 15 s. Only into
	// such a session, showing no permission attention, may a window press Enter.
	PromptsReported bool `json:"prompts_reported"`
	// Why is why the session can't be woken now (Why*): empty when it can.
	Why string `json:"why,omitempty"`
	// MailVia is how its live session reads its mail (cli, mcp: SessionMailVia), absent for none.
	MailVia string `json:"mail_via,omitempty"`
}

// List is the addressbook (crew.list): every active profile, by scope then codename, with its
// presence and whether a wake can reach it.
func (m *Manager) List(ctx context.Context) ([]Entry, error) {
	var out []Entry
	err := m.store.Read(ctx, func(tx Tx) error {
		now := tx.Now()
		profiles, err := tx.ActiveProfiles()
		if err != nil {
			return err
		}
		for _, p := range profiles {
			e := Entry{Codename: p.Codename, Scope: p.Scope, Kind: p.Kind, Presence: PresenceEnded, Why: WhyEnded}
			s, live, err := tx.LiveSession(p.ID)
			if err != nil {
				return err
			}
			if live {
				h, _, err := tx.Host(s.Host)
				if err != nil {
					return err
				}
				e.Presence = m.presence(h, now)
				if e.Reachable, e.Why, err = m.reachability(tx, s, now); err != nil {
					return err
				}
				if e.Why == WhyNoEndpoint && !m.wakesOn(p.Kind) {
					e.Why = WhyNoWakeHere // none could be registered: not a fault of the agent's
				}
				if p.Kind == KindHost && e.Why != WhyHostGone {
					e.Reachable, e.Why = false, WhyHost // a forwarder, never woken: not a fault to report
				}
				_, started, err := tx.Endpoint(s.ID)
				if err != nil {
					return err
				}
				e.PromptsReported = m.promptsReported(p.Kind, s, started || !StartsWithItsEndpoint(p.Kind), now)
				via, err := SessionMailVia(s.MailVia, p.Kind).MarshalText()
				if err != nil {
					return err
				}
				e.MailVia = string(via)
			}
			out = append(out, e)
		}
		return nil
	})
	return out, err
}

// presence is h's lease as crew.list says it.
func (m *Manager) presence(h Host, now time.Time) string {
	switch {
	case now.UnixNano()-h.Renewed <= int64(leaseTTL):
		return PresenceLive
	case now.Sub(m.started) < leaseTTL:
		return PresenceReconnecting
	}
	return PresenceOffline
}

// Reachable reports whether profile's live session can be woken now, in tx: crew.list's reachable,
// for another module's write (the user's sends from a window, which type the text instead when it
// can't be).
func (m *Manager) Reachable(tx Tx, profile string) (bool, error) {
	s, live, err := tx.LiveSession(profile)
	if err != nil || !live {
		return false, err
	}
	if gone, err := m.hostGone(tx, s, tx.Now()); err != nil || gone {
		return false, err
	}
	return sessionReachable(tx, s.ID)
}

// hostGone reports whether session s's host is known gone at now: its process reference names a
// dead process, or its lease lapsed while the daemon is older than a lease (a younger daemon can't
// tell a host coming back from one gone). The session's process went with it: a window killed, with
// no one left to send crew.exit.
func (m *Manager) hostGone(tx Tx, s Session, now time.Time) (bool, error) {
	h, ok, err := tx.Host(s.Host)
	if err != nil || !ok {
		return false, err
	}
	if procDead(h.Proc) {
		return true, nil
	}
	return now.UnixNano()-h.Renewed > int64(leaseTTL) && now.Sub(m.started) >= leaseTTL, nil
}

// sessionReachable is whether live session id can be woken: it has an endpoint, and fewer than
// UnreachableAfter consecutive failed wakes.
func sessionReachable(tx Tx, id string) (bool, error) {
	_, hasEndpoint, err := tx.Endpoint(id)
	if err != nil || !hasEndpoint {
		return false, err
	}
	w, _, err := tx.Wake(id)
	return w.Failures < UnreachableAfter, err
}

// reachability is sessionReachable, and why the live session s can't be woken now (Why*), at now:
// its host gone first.
func (m *Manager) reachability(tx Tx, s Session, now time.Time) (bool, string, error) {
	if gone, err := m.hostGone(tx, s, now); err != nil || gone {
		return false, WhyHostGone, err
	}
	id := s.ID
	_, hasEndpoint, err := tx.Endpoint(id)
	if err != nil || !hasEndpoint {
		return false, WhyNoEndpoint, err
	}
	w, _, err := tx.Wake(id)
	if err != nil {
		return false, "", err
	}
	switch {
	case w.Failures >= UnreachableAfter:
		if c := m.cause(id); c != "" {
			return false, WhyWakesFailing + ": " + c, nil
		}
		return false, WhyWakesFailing, nil
	case w.Failures > 0 && w.NextAt != nil && *w.NextAt > now.UnixNano():
		return true, WhyBackoffUntil + " " + time.Unix(0, *w.NextAt).UTC().Format(time.RFC3339), nil
	}
	return true, "", nil
}
