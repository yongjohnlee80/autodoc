package crewtest

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// runKept are the cells of a scope that its host keeps (docs/decisions/crew.md#a-kept-scope).
func runKept(t *testing.T, setup func(t *testing.T) (*crew.Manager, crew.Store, *Clock, *Enders)) {
	const scope, other = "autodoc:kept", "autodoc:other"
	alive, err := crew.ProcRef(os.Getpid())
	named := err == nil // this system can name a process
	dead := alive + "1" // of another time with this pid: whoever had it is gone

	state := func(t *testing.T, store crew.Store) string {
		t.Helper()
		var s string
		if err := store.Read(t.Context(), func(tx crew.Tx) error {
			sc, _, err := tx.Scope(scope)
			s = sc.State
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return s
	}
	keep := func(t *testing.T, m *crew.Manager, proc string) int64 {
		t.Helper()
		e, err := m.ClaimKept(t.Context(), scope, "run-a", proc)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	// nobodyElse: every way to take the scope is refused, and its owner has it as it was.
	nobodyElse := func(t *testing.T, m *crew.Manager, store crew.Store, e int64) {
		t.Helper()
		ctx := t.Context()
		if _, err := m.Claim(ctx, scope, "run-b", alive); !errors.Is(err, crew.ErrScopeBusy) {
			t.Errorf("another's claim: %v, want ErrScopeBusy", err)
		}
		if _, err := m.ClaimKept(ctx, scope, "run-b", alive); !errors.Is(err, crew.ErrScopeBusy) {
			t.Errorf("another's claim to keep: %v, want ErrScopeBusy", err)
		}
		if _, err := m.Takeover(ctx, scope, "run-b", alive); !errors.Is(err, crew.ErrScopeBusy) {
			t.Errorf("a takeover: %v, want ErrScopeBusy", err)
		}
		eo, err := m.Claim(ctx, other, "run-o", alive)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Adopt(ctx, scope, other, "run-o", eo); !errors.Is(err, crew.ErrScopeBusy) {
			t.Errorf("an adoption: %v, want ErrScopeBusy", err)
		}
		if err := m.Discard(ctx, scope, other, "run-o", eo); !errors.Is(err, crew.ErrScopeBusy) {
			t.Errorf("a discard: %v, want ErrScopeBusy", err)
		}
		if o, err := m.Orphans(ctx); err != nil || slices.ContainsFunc(o, func(o crew.Orphan) bool { return o.Scope == scope }) {
			t.Errorf("the orphans are %v, %v: a kept scope is none", o, err)
		}
		if got, err := m.Claim(ctx, scope, "run-a", alive); err != nil || got != e {
			t.Errorf("its host is back: epoch %d, %v; want %d still", got, err, e)
		}
		if err := m.Renew(ctx, scope, "run-a", e); err != nil {
			t.Errorf("its host renews: %v", err)
		}
		if s := state(t, store); s != crew.ScopeKept {
			t.Errorf("the scope is %q after its host came back", s)
		}
	}
	register := func(t *testing.T, m *crew.Manager, enders *Enders, e int64) string {
		t.Helper()
		r, err := m.Register(t.Context(), crew.Registration{Scope: scope, Run: "run-a", Epoch: e, Codename: "gold", Kind: "claude",
			Instance: "i1", Secret: "0123456789abcdef0123456789abcdef"})
		if err != nil {
			t.Fatal(err)
		}
		enders.mu.Lock()
		enders.Unhandled = map[string]int{r.Profile: 1} // mail that would make an orphan of its scope
		enders.mu.Unlock()
		return r.Session
	}

	t.Run("a kept scope is its host's however long the daemon was away", func(t *testing.T) {
		m, store, clock, enders := setup(t)
		e := keep(t, m, alive)
		s := register(t, m, enders, e)
		nobodyElse(t, m, store, e)
		clock.Advance(100 * time.Hour)
		nobodyElse(t, m, store, e)
		if err := store.Read(t.Context(), func(tx crew.Tx) error { _, err := m.GuardSession(tx, s); return err }); err != nil {
			t.Errorf("its agent's session after that: %v", err)
		}
	})

	t.Run("a scope that is held becomes kept at the same epoch", func(t *testing.T) {
		m, store, _, _ := setup(t)
		e, err := m.Claim(t.Context(), scope, "run-a", alive)
		if err != nil {
			t.Fatal(err)
		}
		if got := keep(t, m, alive); got != e || state(t, store) != crew.ScopeKept {
			t.Errorf("epoch %d, state %q; want %d and kept", got, state(t, store), e)
		}
	})

	t.Run("a kept scope whose host is dead is as any other", func(t *testing.T) {
		if !named {
			t.Skip("this system names no process")
		}
		m, store, _, enders := setup(t)
		e := keep(t, m, dead)
		s := register(t, m, enders, e)
		k, err := m.Keeps(t.Context())
		if err != nil || len(k) != 1 || k[0].Presence != crew.PresenceEnded {
			t.Errorf("it is listed as %+v, %v", k, err)
		}
		got, err := m.Claim(t.Context(), scope, "run-b", alive)
		if err != nil || got != e+1 || state(t, store) != crew.ScopeLive {
			t.Errorf("a claim: epoch %d, %v, state %q", got, err, state(t, store))
		}
		wantEnded(t, store, enders, s, crew.EndedReclaim)
	})

	t.Run("a release frees a kept scope", func(t *testing.T) {
		m, store, _, _ := setup(t)
		e := keep(t, m, alive)
		if err := m.Release(t.Context(), scope, "run-a", e); err != nil {
			t.Fatal(err)
		}
		if s := state(t, store); s != crew.ScopeLive {
			t.Errorf("it is %q", s)
		}
		if got, err := m.Claim(t.Context(), scope, "run-b", alive); err != nil || got != e+1 {
			t.Errorf("the next claim: epoch %d, %v", got, err)
		}
	})

	t.Run("the user lets a kept scope go, the one that was shown", func(t *testing.T) {
		m, store, clock, enders := setup(t)
		ctx := t.Context()
		e := keep(t, m, alive)
		s := register(t, m, enders, e)
		k, err := m.Keeps(ctx)
		if err != nil || len(k) != 1 || k[0].Scope != scope || k[0].Epoch != e || k[0].Presence != crew.PresenceLive || !slices.Equal(k[0].Agents, []string{"gold"}) {
			t.Fatalf("it is listed as %+v, %v", k, err)
		}
		for _, wrong := range []int64{e - 1, e + 1} {
			if err := m.LetGo(ctx, scope, wrong); !errors.Is(err, crew.ErrStaleEpoch) {
				t.Errorf("epoch %d is let go: %v", wrong, err)
			}
		}
		nobodyElse(t, m, store, e)
		clock.Advance(time.Second)
		if err := m.LetGo(ctx, scope, e); err != nil {
			t.Fatal(err)
		}
		wantEnded(t, store, enders, s, crew.EndedLetGo)
		if err := m.Renew(ctx, scope, "run-a", e); !errors.Is(err, crew.ErrStaleEpoch) {
			t.Errorf("its old host renews: %v, want ErrStaleEpoch", err)
		}
		if err := m.LetGo(ctx, scope, e); !errors.Is(err, crew.ErrStaleEpoch) {
			t.Errorf("it is let go twice: %v", err)
		}
		if k, err := m.Keeps(ctx); err != nil || len(k) != 0 {
			t.Errorf("then kept: %+v, %v", k, err)
		}
		if got, err := m.Claim(ctx, scope, "run-b", alive); err != nil || got <= e+1 {
			t.Errorf("the next claim: epoch %d, %v; want one above every earlier", got, err)
		}
		if err := m.LetGo(ctx, scope, e+2); !errors.Is(err, crew.ErrStaleEpoch) {
			t.Errorf("a scope that nobody keeps is let go: %v", err)
		}
	})

	t.Run("a scope is kept for a process that is named", func(t *testing.T) {
		if !named {
			t.Skip("this system names no process")
		}
		m, _, _, _ := setup(t)
		for _, proc := range []string{"", "nonsense"} {
			if _, err := m.ClaimKept(t.Context(), scope, "run-a", proc); !errors.Is(err, crew.ErrInvalid) {
				t.Errorf("a claim to keep for %q: %v, want ErrInvalid", proc, err)
			}
		}
	})

	t.Run("owning a scope is not being there", func(t *testing.T) {
		_, store, clock, _ := setup(t)
		m := crew.New(store, crew.WithSessionEnder(&Enders{}), crew.WithStarted(clock.Now().Add(-time.Hour)))
		e := keep(t, m, alive)
		clock.Advance(91 * time.Second)
		host := func() (h crew.Host) {
			if err := store.Read(t.Context(), func(tx crew.Tx) (err error) { h, _, err = tx.Host(scope); return err }); err != nil {
				t.Fatal(err)
			}
			return h
		}
		if m.HostPresent(host(), clock.Now()) {
			t.Error("a host not heard for longer than its lease is there")
		}
		if k, err := m.Keeps(t.Context()); err != nil || len(k) != 1 || k[0].Presence != crew.PresenceOffline || k[0].Epoch != e {
			t.Errorf("it is listed as %+v, %v", k, err)
		}
		young := crew.New(store, crew.WithSessionEnder(&Enders{}), crew.WithStarted(clock.Now().Add(-time.Second)))
		if !young.HostPresent(host(), clock.Now()) {
			t.Error("a daemon just started takes a host that is coming back for gone")
		}
		if named {
			h := host()
			h.Proc = dead
			if young.HostPresent(h, clock.Now()) {
				t.Error("a host whose process is dead is coming back")
			}
		}
	})
}
