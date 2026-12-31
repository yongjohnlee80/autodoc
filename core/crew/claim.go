package crew

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

// leaseTTL is how long a host's ownership lasts unrenewed
// (docs/decisions/crew.md#scopes-and-fenced-ownership); hosts renew every 30 s.
const leaseTTL = 90 * time.Second

// free reports whether h's owner may be replaced at now: it released the scope, its lease lapsed,
// or its process is known to be dead. An unknown process is not dead: the lease decides.
func free(h Host, now time.Time) bool {
	return len(h.Incarnation) == 0 || now.Sub(time.Unix(0, h.Renewed)) > leaseTTL || procDead(h.Proc)
}

// owned is a scope that a host may hold: every other state is adoption's, which ends it.
func (sc Scope) owned() bool { return sc.State == ScopeLive || sc.State == ScopeKept }

// open reports whether another host may claim sc, or adopt it, from h at now. A kept scope is not
// freed by time, only by its release, its process known dead, or the user (LetGo): its host may be
// alive while the daemon was away, and its agents with it.
func open(sc Scope, h Host, now time.Time) bool {
	if sc.State == ScopeKept {
		return len(h.Incarnation) == 0 || procDead(h.Proc)
	}
	return free(h, now)
}

// HostPresent is whether h's host is there at now, which is not whether it owns its scope: claimed,
// its process not known dead, and renewed within its lease, or the daemon younger than a lease, when
// hosts are still coming back. Mail's fallback says by it whether a job's host is away.
func (m *Manager) HostPresent(h Host, now time.Time) bool {
	return !free(h, now) || len(h.Incarnation) > 0 && !procDead(h.Proc) && now.Sub(m.started) < leaseTTL
}

// scopeKinds are the scopes a host may claim, by prefix; "global" (the human's) is never claimed.
var scopeKinds = map[string]string{"autovim:": "autovim", "nvim:": "nvim", "autodoc:": "autodoc"}

// kindOf is scope's kind, or "" for an id no host may claim.
func kindOf(scope string) string {
	for prefix, kind := range scopeKinds {
		if name, ok := strings.CutPrefix(scope, prefix); ok && name != "" && !strings.ContainsAny(name, " \t\n") {
			return kind
		}
	}
	return ""
}

// checkClaim refuses a scope id no host may claim, or an empty run token.
func checkClaim(scope, run string) error {
	if len(scope) > MaxIdent {
		return fmt.Errorf("%w: a scope of %d bytes, at most %d", ErrInvalid, len(scope), MaxIdent)
	}
	if kindOf(scope) == "" {
		return fmt.Errorf("%w: scope %q is not autovim:, nvim: or autodoc:<name>", ErrInvalid, scope)
	}
	if run == "" {
		return fmt.Errorf("%w: an empty run token", ErrInvalid)
	}
	return nil
}

// Claim claims scope for run's process, or reattaches it when that process already holds it
// (docs/decisions/crew.md#scopes-and-fenced-ownership). One write:
//   - the holder is this run and proc: a reattach, the same epoch (a daemon reconnect, or a retry
//     of a claim whose answer was lost);
//   - the holder is free: a claim, epoch + 1; every live session of the scope ends ('reclaim');
//   - otherwise ErrScopeBusy.
//
// A scope adoption has ended ('gone') or is moving ('adopting') is never claimed again.
func (m *Manager) Claim(ctx context.Context, scope, run, proc string) (int64, error) {
	return m.claim(ctx, scope, run, proc, false, false)
}

// ClaimKept claims scope as Claim does and keeps it (docs/decisions/crew.md#a-kept-scope): from then
// on it is run's until it releases it, its process is known dead, or the user lets it go. It names
// its process, or nobody could tell that it died, wherever this system can name one.
func (m *Manager) ClaimKept(ctx context.Context, scope, run, proc string) (int64, error) {
	if _, ok := parseProc(proc); !ok {
		if _, err := procs.ref(os.Getpid()); err == nil {
			return 0, fmt.Errorf("%w: a scope is kept for a process: %q names none", ErrInvalid, proc)
		}
	}
	return m.claim(ctx, scope, run, proc, false, true)
}

// Takeover claims scope as Claim does, but from a holder that is not free, after the user agreed
// (docs/decisions/crew.md#scopes-and-fenced-ownership): the old owner is fenced by the new epoch,
// and its sessions end ('takeover'). A kept scope isn't taken over: the user lets it go first (LetGo).
func (m *Manager) Takeover(ctx context.Context, scope, run, proc string) (int64, error) {
	return m.claim(ctx, scope, run, proc, true, false)
}

func (m *Manager) claim(ctx context.Context, scope, run, proc string, force, keep bool) (int64, error) {
	if err := checkClaim(scope, run); err != nil {
		return 0, err
	}
	var epoch int64
	err := m.write(ctx, func(tx Tx, after *afterCommit) error {
		now := tx.Now()
		sc, scoped, err := tx.Scope(scope)
		if err != nil {
			return err
		}
		if scoped && !sc.owned() {
			return ErrScopeBusy
		}
		h, held, err := tx.Host(scope)
		if err != nil {
			return err
		}
		if held && len(h.Incarnation) > 0 && bytes.Equal(h.Incarnation, sha(run)) && h.Proc == proc {
			h.Renewed = now.UnixNano() // a reattach: the same process, the same epoch
			epoch = h.Epoch
			if keep && sc.State != ScopeKept {
				sc.State = ScopeKept
				if err := tx.PutScope(sc); err != nil {
					return err
				}
			}
			return tx.PutHost(h)
		}
		if held && !open(sc, h, now) && (!force || sc.State == ScopeKept) {
			return ErrScopeBusy
		}
		state := ScopeLive
		if keep {
			state = ScopeKept
		}
		if !scoped {
			sc = Scope{ID: scope, Kind: kindOf(scope), Created: now.UnixNano()}
		}
		if sc.State != state {
			sc.State = state
			if err := tx.PutScope(sc); err != nil {
				return err
			}
		}
		why := EndedReclaim
		if force {
			why = EndedTakeover
		}
		if err := m.endScopeSessions(tx, after, scope, why); err != nil {
			return err
		}
		epoch = h.Epoch + 1
		return tx.PutHost(Host{ID: scope, Epoch: epoch, Incarnation: sha(run), Proc: proc, Renewed: now.UnixNano()})
	})
	return epoch, err
}

// Release gives scope back on a clean exit (docs/decisions/crew.md#scopes-and-fenced-ownership):
// its sessions end ('exit'), and the incarnation is cleared, so this run can never reattach. The
// next claim takes a new epoch.
func (m *Manager) Release(ctx context.Context, scope, run string, epoch int64) error {
	return m.write(ctx, func(tx Tx, after *afterCommit) error {
		if err := guardHost(tx, scope, run, epoch); err != nil {
			return err
		}
		if err := m.endScopeSessions(tx, after, scope, EndedExit); err != nil {
			return err
		}
		h, _, err := tx.Host(scope)
		if err != nil {
			return err
		}
		h.Incarnation = nil
		if err := tx.PutHost(h); err != nil {
			return err
		}
		return m.unkeep(tx, scope)
	})
}

// LetGo takes a kept scope from its host, there or not, for the user
// (docs/decisions/crew.md#a-kept-scope): its sessions end ('let_go') and its epoch rises, so its host
// can do nothing more with it, and the scope is live and free. epoch is the one the user was shown: a
// scope that changed hands since, or is kept no more, is ErrStaleEpoch, and nothing changes.
func (m *Manager) LetGo(ctx context.Context, scope string, epoch int64) error {
	return m.write(ctx, func(tx Tx, after *afterCommit) error {
		sc, ok, err := tx.Scope(scope)
		if err != nil {
			return err
		}
		h, held, err := tx.Host(scope)
		if err != nil {
			return err
		}
		if !ok || !held || sc.State != ScopeKept || h.Epoch != epoch {
			return ErrStaleEpoch
		}
		if err := m.endScopeSessions(tx, after, scope, EndedLetGo); err != nil {
			return err
		}
		h.Epoch, h.Incarnation = h.Epoch+1, nil
		if err := tx.PutHost(h); err != nil {
			return err
		}
		return m.unkeep(tx, scope)
	})
}

// unkeep makes a kept scope what every other is.
func (m *Manager) unkeep(tx Tx, scope string) error {
	sc, ok, err := tx.Scope(scope)
	if err != nil || !ok || sc.State != ScopeKept {
		return err
	}
	sc.State = ScopeLive
	return tx.PutScope(sc)
}

// Kept is a scope that a host keeps (crew.kept), for the user to let go.
type Kept struct {
	Scope    string   `json:"scope"`
	Epoch    int64    `json:"epoch"`
	Presence string   `json:"presence"` // its host's: live, reconnecting, offline, or ended when its process is known dead
	Agents   []string `json:"agents"`   // the codenames with a live session
}

// Keeps are the kept scopes, by id.
func (m *Manager) Keeps(ctx context.Context) ([]Kept, error) {
	out := []Kept{}
	err := m.store.Read(ctx, func(tx Tx) error {
		now := tx.Now()
		profiles, err := tx.ActiveProfiles()
		if err != nil {
			return err
		}
		for _, kind := range slices.Sorted(maps.Values(scopeKinds)) {
			scopes, err := tx.Scopes(kind)
			if err != nil {
				return err
			}
			for _, sc := range scopes {
				if sc.State != ScopeKept {
					continue
				}
				h, _, err := tx.Host(sc.ID)
				if err != nil {
					return err
				}
				k := Kept{Scope: sc.ID, Epoch: h.Epoch, Presence: m.presence(h, now), Agents: []string{}}
				if procDead(h.Proc) {
					k.Presence = PresenceEnded
				}
				for _, p := range profiles {
					if p.Scope != sc.ID {
						continue
					}
					if _, live, err := tx.LiveSession(p.ID); err != nil {
						return err
					} else if live {
						k.Agents = append(k.Agents, p.Codename)
					}
				}
				out = append(out, k)
			}
		}
		return nil
	})
	slices.SortFunc(out, func(a, b Kept) int { return strings.Compare(a.Scope, b.Scope) })
	return out, err
}

// endScopeSessions ends every live session of scope, for why, in tx (after: endSession).
func (m *Manager) endScopeSessions(tx Tx, after *afterCommit, scope, why string) error {
	live, err := tx.LiveSessionsOfScope(scope)
	if err != nil {
		return err
	}
	for _, s := range live {
		if err := m.endSession(tx, after, s, why); err != nil {
			return err
		}
	}
	return nil
}

// endSession ends s in tx and applies what follows from it, in the same transaction: its
// endpoint goes, its attention clears, its wake row goes (an ended session is never woken again, and
// a row kept for every session ever made each scheduler sweep read the crew's whole history), and the
// mail module's effect on its deliveries (SessionEnder). Its endpoint's secret
// is forgotten once tx has committed (after), never before: an end that rolls back keeps it.
func (m *Manager) endSession(tx Tx, after *afterCommit, s Session, why string) error {
	at := tx.Now().UnixNano()
	s.Ended, s.EndedWhy = &at, why
	if err := tx.PutSession(s); err != nil {
		return err
	}
	if err := tx.DeleteEndpoint(s.ID); err != nil {
		return err
	}
	after.ended = append(after.ended, s.ID)
	if err := clearAttention(tx, s.ID); err != nil {
		return err
	}
	// An ended session is never announced to, and nothing writes its row again: every later write
	// of a wake reads the row first (an attempt's end, a timeout) or is for a live session
	// (RaisePending), so a gone row stays gone.
	if err := tx.DeleteWake(s.ID); err != nil {
		return err
	}
	if m.ender != nil {
		return m.ender.EndSessionDeliveries(tx, s, why)
	}
	return nil
}
