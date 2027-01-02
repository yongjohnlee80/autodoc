package sessionhost

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/golib/server/rpc"
)

// serving counts the times that a session's agents are served without a window, and says of each when it
// begins and when it is told to end.
type serving struct {
	begun, ended chan Alone
	hold         chan struct{} // when set, one goes on after its end was asked until this is closed
}

func (v *serving) run(ctx context.Context, a Alone) {
	v.begun <- a
	<-ctx.Done()
	if v.hold != nil {
		<-v.hold
	}
	v.ended <- a
}

func aloneStage(t *testing.T, v *serving, after time.Duration) (*stage, *played) {
	t.Helper()
	v.begun, v.ended = make(chan Alone, 10), make(chan Alone, 10)
	d := newPlayed()
	proc, _ := crew.ProcRef(os.Getpid())
	return newStage(t, Options{Daemon: d, Scope: keptScope, Proc: proc, Alone: v.run, AloneAfter: after}), d
}

func (s *stage) alone(what string, c chan Alone) Alone {
	s.t.Helper()
	select {
	case a := <-c:
		return a
	case <-time.After(10 * time.Second):
		s.t.Fatalf("never: %s", what)
	}
	return Alone{}
}

// TestTheAgentsAreServedWhileNoWindowIsThere, and not beside one that is; a window that is back at once
// changes nothing; and the host's end waits for what had begun.
func TestTheAgentsAreServedWhileNoWindowIsThere(t *testing.T) {
	v := &serving{}
	s, _ := aloneStage(t, v, 150*time.Millisecond)
	w := s.window(false, nil)
	time.Sleep(250 * time.Millisecond)
	w.Leave()
	s.until("the host without a window", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return s.h.at == nil })
	w = s.window(false, nil) // back at once
	time.Sleep(250 * time.Millisecond)
	if n := len(v.begun); n != 0 {
		t.Fatalf("the agents were served %d times beside a window", n)
	}
	w.Leave()
	s.alone("served without a window", v.begun)
	if len(v.ended) != 0 {
		t.Error("it ended with no window there")
	}
	w = s.window(false, nil)
	s.alone("its end when one comes", v.ended)
	w.Leave()
	s.alone("served again", v.begun)

	v.hold = make(chan struct{})
	s.h.end("by the user")
	select {
	case <-s.over:
		t.Error("the host was over before what it had begun")
	case <-time.After(50 * time.Millisecond):
	}
	close(v.hold)
	s.wait("the host's end", s.over)
}

// TestACrewCallOfOneWhoHoldsItThroughTheHost: a claim and a renewal say how the crew is, a release ends
// nothing, and what is passed on is without the caller's own run.
func TestACrewCallOfOneWhoHoldsItThroughTheHost(t *testing.T) {
	v := &serving{}
	s, d := aloneStage(t, v, time.Millisecond)
	a := s.alone("served", v.begun)
	ctx := t.Context()
	var out any
	s.until("the claim", func() bool {
		var err error
		out, err = a.Call(ctx, "crew.claim", keptScope, "mine", "", true)
		return err == nil
	})
	if m, _ := out.(map[string]any); m["epoch"] != int64(1) {
		t.Errorf("the claim answers %v", out)
	}
	if _, err := a.Call(ctx, "crew.renew", keptScope, "mine", int64(1)); err != nil {
		t.Errorf("a renewal: %v", err)
	}
	if _, err := a.Call(ctx, "crew.release", keptScope, "mine", int64(1)); err != nil {
		t.Errorf("a release: %v", err)
	}
	if kept, err := d.m.Keeps(ctx); err != nil || len(kept) != 1 {
		t.Fatalf("after the release it is kept: %+v, %v", kept, err)
	}
	if _, err := a.Call(ctx, "crew.register", append([]any{keptScope, "mine", int64(1)}, registering("gold")...)...); err != nil {
		t.Errorf("a registration by a run of its own: %v", err)
	}
	if err := d.m.LetGo(ctx, keptScope, 1); err != nil {
		t.Fatal(err)
	}
	_, _ = a.Call(ctx, "crew.exit", keptScope, "mine", int64(1), "x", crew.EndedExit)
	for verb, code := range map[string]int64{"crew.claim": crew.CodeScopeBusy, "crew.renew": crew.CodeStaleEpoch} {
		var e *rpc.Error
		if _, err := a.Call(ctx, verb, keptScope, "mine", int64(1), true); !errors.As(err, &e) || e.Code != code {
			t.Errorf("%s of a crew that was let go: %v", verb, err)
		}
	}
}

// TestWhoServesAloneAsksAsTheSession: what serves the agents without a window has the session's daemon: its
// store, and the verbs that aren't the crew's, while the session holds its scope; without it they are
// refused.
func TestWhoServesAloneAsksAsTheSession(t *testing.T) {
	v := &serving{}
	s, d := aloneStage(t, v, time.Millisecond)
	w := s.window(false, nil)
	s.until("the crew held", func() bool { return w.Crew().State == CrewHeld })
	w.Leave()
	a := s.alone("served", v.begun)
	if a.StoreID() != d.StoreID() || a.DaemonAddress() != "" { // this daemon's connection doesn't say where it is
		t.Errorf("its store %q, want %q; its daemon at %q", a.StoreID(), d.StoreID(), a.DaemonAddress())
	}
	if _, err := a.Call(t.Context(), "doc.read"); err == nil || err.Error() != "no such verb: doc.read" { // this daemon's own answer
		t.Errorf("a verb of everybody's: %v, want the daemon asked", err)
	}
	d.down()
	s.until("the crew away", func() bool { return s.h.crew.is().State != CrewHeld })
	if _, err := a.Call(t.Context(), "doc.read"); !errors.Is(err, ErrCrewAway) {
		t.Errorf("with the daemon away: %v, want %v", err, ErrCrewAway)
	}
}

// TestACrewVerbThroughTheHost: a claim and a renewal are answered from how the crew is, a release does
// nothing, and another verb of the crew's is asked with what comes after its scope, run and epoch, or, where
// it names another scope first, with that one. Any other verb is the caller's own.
func TestACrewVerbThroughTheHost(t *testing.T) {
	var asked []any
	ask := func(verb string, tail []any) (any, error) { asked = append([]any{verb}, tail...); return "answer", nil }
	as := func(c Crew) func() Crew { return func() Crew { return c } }
	for state, want := range map[CrewState]error{CrewHeld: nil, CrewLost: ErrCrewLost, CrewAway: ErrCrewAway} {
		for _, verb := range []string{"crew.claim", "crew.renew"} {
			got, err, ok := CrewCallAs(verb, nil, as(Crew{State: state, Epoch: 7}), ask)
			if !ok || want == nil && (err != nil || got.(map[string]any)["epoch"] != int64(7)) || want != nil && (err == nil || !strings.Contains(err.Error(), want.Error())) {
				t.Errorf("%s, the crew %v: %v %v %v, want %v", verb, state, got, err, ok, want)
			}
		}
	}
	if _, err, ok := CrewCallAs("crew.release", nil, as(Crew{}), ask); !ok || err != nil || asked != nil {
		t.Errorf("a release: %v %v, asked %v; want nothing done", err, ok, asked)
	}
	for _, c := range []struct {
		verb   string
		params []any
		want   []any
	}{
		{"crew.exit", []any{"scope", "run", int64(1), "session", "why"}, []any{"crew.exit", "session", "why"}},
		{"crew.adopt", []any{"from", "scope", "run", int64(1)}, []any{"crew.adopt", "from"}},
		{"crew.exit", []any{"scope"}, nil}, // too few to be the crew's
		{"doc.read", []any{"kb", "a.md", "x", "y"}, nil},
	} {
		asked = nil
		if _, _, ok := CrewCallAs(c.verb, c.params, as(Crew{State: CrewHeld}), ask); ok != (c.want != nil) || !slices.Equal(asked, c.want) {
			t.Errorf("%s %v: asked %v, want %v", c.verb, c.params, asked, c.want)
		}
	}
}
