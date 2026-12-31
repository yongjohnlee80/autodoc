package sessionhost

import (
	"context"
	"errors"
	"os"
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

// TestWhatIsTypedForNobody: one paste, that nothing in the text ends or turns into a key, into the
// agent alone, and only when its program takes one.
func TestWhatIsTypedForNobody(t *testing.T) {
	v := &serving{}
	s, _ := aloneStage(t, v, time.Millisecond)
	w := s.window(false, nil)
	s.until("the crew held", func() bool { return w.Crew().State == CrewHeld })
	_, other := s.open(w) // a terminal of that name that is no agent
	p := plan
	p.Label, p.Crew = "gold", s.register(w, "gold")
	if _, err := w.Open(p); err != nil {
		t.Fatal(err)
	}
	prog := <-s.plays
	w.Leave()
	a := s.alone("served", v.begun)

	if err := a.Paste("gold", "text"); !errors.Is(err, ErrNoPaste) {
		t.Errorf("into a program that takes no paste: %v", err)
	}
	prog.print("\x1b[?2004h")
	s.until("the paste taken", func() bool {
		return a.Paste("gold", "one\ntwo\x1b[201~\rrm -rf\x03\u009b201~ 한\tx") == nil
	})
	if err := a.Enter("gold"); err != nil {
		t.Error(err)
	}
	want := "\x1b[200~one\rtwo[201~rm -rf201~ 한\tx\x1b[201~\r"
	s.until("what is typed", func() bool { return strings.HasSuffix(prog.got(), "~\r") })
	if got := prog.got(); got != want {
		t.Errorf("typed %q, want %q", got, want)
	}
	for _, name := range []string{"an agent", "nobody"} {
		if a.Paste(name, "x") == nil || a.Enter(name) == nil {
			t.Errorf("%q is typed into", name)
		}
	}
	prog.exit(0)
	s.until("an agent that ended is typed into no more", func() bool { return a.Paste("gold", "x") != nil })
	if other.got() != "" {
		t.Errorf("the other terminal got %q", other.got())
	}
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
