package sessionhost

import (
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/golib/server/rpc"
)

func crewStage(t *testing.T) (*stage, *played, *Window) {
	t.Helper()
	d := newPlayed()
	proc, _ := crew.ProcRef(os.Getpid())
	s := newStage(t, Options{Daemon: d, Scope: keptScope, Proc: proc})
	w := s.window(false, nil)
	s.until("the crew held", func() bool { return w.Crew().State == CrewHeld })
	return s, d, w
}

func registering(name string) []any {
	return []any{name, "claude", "7", "i-" + name, "0123456789abcdef0123456789abcdef", false, ""}
}

func (s *stage) register(w *Window, name string) string {
	s.t.Helper()
	v, err := w.CrewCall(s.t.Context(), "crew.register", registering(name)...)
	if err != nil {
		s.t.Fatal(err)
	}
	m, _ := v.(map[string]any)
	id, _ := m["session"].(string)
	return id
}

// TestAnAgentOutlivesItsWindowInTheCrew, and its session ends with its program, a window there or not.
func TestAnAgentOutlivesItsWindowInTheCrew(t *testing.T) {
	s, d, w := crewStage(t)
	if c := w.Crew(); c.Scope != keptScope || c.Epoch != 1 {
		t.Errorf("the crew is %+v", c)
	}
	id := s.register(w, "gold")
	p := plan
	p.Crew = id
	if _, err := w.Open(p); err != nil {
		t.Fatal(err)
	}
	prog := <-s.plays
	left := s.register(w, "vision") // never started
	w.Leave()
	s.until("the end of what was never started", func() bool { return !d.alive(t, left) })
	if !d.alive(t, id) {
		t.Fatal("the agent's session ended with the window")
	}
	prog.exit(0)
	s.until("the session's end with its program", func() bool { return !d.alive(t, id) })
	w = s.window(false, nil)
	if c := w.Crew(); c.State != CrewHeld || c.Epoch != 1 {
		t.Errorf("the next window finds the crew %+v", c)
	}
	again := registering("gold")
	again[instanceParam] = "another"
	if _, err := w.CrewCall(t.Context(), "crew.register", again...); err != nil {
		t.Errorf("the codename again: %v", err)
	}
}

// TestWhatAWindowMayAskOfTheCrew: two verbs, and the daemon's refusals as they are.
func TestWhatAWindowMayAskOfTheCrew(t *testing.T) {
	s, d, w := crewStage(t)
	for _, verb := range []string{"crew.claim", "crew.release", "crew.renew", "crew.let_go", "crew.takeover", "todos.list"} {
		if _, err := w.CrewCall(t.Context(), verb); err == nil {
			t.Errorf("%s is asked", verb)
		}
	}
	for _, ask := range [][]any{
		{"crew.adopt", "autodoc:other", keptScope, s.h.crew.run, int64(1)},
		{"inbox.forward", keptScope, s.h.crew.run, int64(1), "store", int64(7), "task"},
	} {
		verb, tail := ask[0].(string), ask[4:]
		if NamesOther(verb) {
			tail = ask[1:2]
		}
		if _, err := w.CrewCall(t.Context(), verb, tail...); err != nil {
			t.Error(err)
		}
		d.set(func() {
			if !reflect.DeepEqual(d.asked, ask) {
				t.Errorf("the daemon was asked %v, want %v", d.asked, ask)
			}
		})
	}
	s.register(w, "gold")
	other := registering("gold")
	other[1] = "codex" // the same instance, as something else
	var refused *rpc.Error
	if _, err := w.CrewCall(t.Context(), "crew.register", other...); !errors.As(err, &refused) || refused.Code != crew.CodeInstanceReused {
		t.Errorf("an instance used twice: %v", err)
	}
	if err := d.m.LetGo(t.Context(), keptScope, 1); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := w.CrewCall(t.Context(), "crew.register", registering("vision")...); err == nil {
			t.Error("an agent is registered in a crew that was let go")
		}
	}
	s.until("the window told", func() bool { return w.Crew().State == CrewLost })
}

// TestARegistrationNobodyWaitsFor is ended: its answer was lost, and then its window went.
func TestARegistrationNobodyWaitsFor(t *testing.T) {
	s, d, w := crewStage(t)
	d.set(func() { d.lose = 1 })
	if _, err := w.CrewCall(t.Context(), "crew.register", registering("gold")...); err == nil {
		t.Fatal("the answer was not lost")
	}
	w.Leave()
	s.until("the codename free", func() bool {
		l, err := d.m.List(t.Context())
		return err == nil && len(l) == 1 && l[0].Presence == crew.PresenceEnded
	})
}

// TestTheEndOfASessionGivesItsScopeBack, and a daemon that is away holds up no end.
func TestTheEndOfASessionGivesItsScopeBack(t *testing.T) {
	s, d, w := crewStage(t)
	id := s.register(w, "gold")
	w.End()
	s.wait("the host's end", s.over)
	if kept, err := d.m.Keeps(t.Context()); err != nil || len(kept) != 0 || d.alive(t, id) {
		t.Errorf("after the end it is kept: %+v, %v", kept, err)
	}
	s, d, w = crewStage(t)
	d.down()
	at := time.Now()
	w.End()
	s.wait("the host's end", s.over)
	if took := time.Since(at); took > 5*time.Second {
		t.Errorf("it took %v", took)
	}
}

// TestAJobForAWindowThatIsGone is kept for whoever asks next: the next window, one that took the
// session over, and what serves the agents without one. It is given once.
func TestAJobForAWindowThatIsGone(t *testing.T) {
	jobs := func(v any) []any { m, _ := v.(map[string]any); l, _ := m["jobs"].([]any); return l }
	for _, how := range []string{"it left", "it was taken over", "nobody came"} {
		t.Run(how, func(t *testing.T) {
			d := newPlayed()
			proc, _ := crew.ProcRef(os.Getpid())
			v := &serving{begun: make(chan Alone, 10), ended: make(chan Alone, 10)}
			s := newStage(t, Options{Daemon: d, Scope: keptScope, Proc: proc, Alone: v.run, AloneAfter: time.Millisecond, LetGo: time.Millisecond})
			w := s.window(false, nil)
			s.until("the crew held", func() bool { return w.Crew().State == CrewHeld })
			go func() { _, _ = w.CrewCall(t.Context(), "mail.fallbacks", int64(25000)) }()
			<-d.asking
			var next *Window
			if how == "it was taken over" {
				next = s.window(true, nil)
			} else {
				w.Leave()
				s.until("the host without a window", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return s.h.at == nil })
			}
			d.due <- map[string]any{"id": "j1"}
			s.until("the job kept", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return len(s.h.jobs) == 1 })
			ask := func() (any, error) { return next.CrewCall(t.Context(), "mail.fallbacks", int64(25000)) }
			switch how {
			case "it left":
				next = s.window(false, nil)
			case "nobody came":
				a := s.alone("served", v.begun)
				ask = func() (any, error) {
					return a.Call(t.Context(), "mail.fallbacks", keptScope, "mine", int64(1), int64(25000))
				}
			}
			if got, err := ask(); err != nil || len(jobs(got)) != 1 || jobID(jobs(got)[0]) != "j1" {
				t.Fatalf("whoever asks next gets %v, %v", got, err)
			}
			go func() { <-d.asking; d.due <- map[string]any{"id": "j2"} }()
			if got, err := ask(); err != nil || len(jobs(got)) != 1 || jobID(jobs(got)[0]) != "j2" {
				t.Errorf("then it gets %v, %v", got, err)
			}
		})
	}
}

// TestAJobIsTheSessionsUntilItIsReported: a window that was given one, and went before it reported it,
// may never have taken it: the next one is given it as it was. Reported, it is given to nobody.
func TestAJobIsTheSessionsUntilItIsReported(t *testing.T) {
	jobs := func(v any) (out []string) {
		m, _ := v.(map[string]any)
		l, _ := m["jobs"].([]any)
		for _, j := range l {
			out = append(out, jobID(j))
		}
		return out
	}
	for _, how := range []string{"it left", "its connection broke", "it was taken over"} {
		t.Run(how, func(t *testing.T) {
			s, d, w := crewStage(t)
			ask := func(w *Window) []string {
				t.Helper()
				v, err := w.CrewCall(t.Context(), "mail.fallbacks", int64(25000))
				if err != nil {
					t.Fatal(err)
				}
				return jobs(v)
			}
			give := func(id string) { go func() { <-d.asking; d.due <- map[string]any{"id": id, "lease": "lease"} }() }
			next := func(w *Window) *Window {
				t.Helper()
				if how == "it was taken over" {
					return s.window(true, nil)
				}
				if how == "it left" {
					w.Leave()
				} else {
					s.h.mu.Lock()
					_ = s.h.at.conn.Close()
					s.h.mu.Unlock()
				}
				s.until("the host without a window", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return s.h.at == nil })
				return s.window(false, nil)
			}
			give("j1")
			if got := ask(w); !reflect.DeepEqual(got, []string{"j1"}) {
				t.Fatalf("the first is given %v", got)
			}
			give("j2")
			if got := ask(w); !reflect.DeepEqual(got, []string{"j2"}) {
				t.Fatalf("while it has one, it is given %v", got)
			}
			if _, err := w.CrewCall(t.Context(), "mail.fallback_done", "j2", "lease", "delivered"); err != nil {
				t.Fatal(err)
			}
			w = next(w)
			if got := ask(w); !reflect.DeepEqual(got, []string{"j1"}) {
				t.Fatalf("the next is given %v", got)
			}
			if _, err := w.CrewCall(t.Context(), "mail.fallback_done", "j1", "lease", "delivered"); err != nil {
				t.Fatal(err)
			}
			w = next(w)
			give("j3")
			if got := ask(w); !reflect.DeepEqual(got, []string{"j3"}) {
				t.Errorf("after the report the next is given %v", got)
			}
		})
	}
}

// TestAJobOfACrewThatWasLetGo is given to nobody, though the session's process has it, and hasn't heard
// yet that the scope is not its own.
func TestAJobOfACrewThatWasLetGo(t *testing.T) {
	for _, alone := range []bool{false, true} {
		d := newPlayed()
		proc, _ := crew.ProcRef(os.Getpid())
		v := &serving{begun: make(chan Alone, 10), ended: make(chan Alone, 10)}
		s := newStage(t, Options{Daemon: d, Scope: keptScope, Proc: proc, Alone: v.run, AloneAfter: time.Millisecond})
		w := s.window(false, nil)
		s.until("the crew held", func() bool { return w.Crew().State == CrewHeld })
		go func() { <-d.asking; d.due <- map[string]any{"id": "j1"} }()
		if _, err := w.CrewCall(t.Context(), "mail.fallbacks", int64(25000)); err != nil {
			t.Fatal(err)
		}
		w.Leave()
		s.until("the host without a window", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return s.h.at == nil })
		if err := d.m.LetGo(t.Context(), keptScope, 1); err != nil {
			t.Fatal(err)
		}
		if s.h.crew.is().State != CrewHeld {
			t.Fatal("it has heard already: this shows nothing")
		}
		var got any
		var err error
		if alone {
			got, err = s.alone("served", v.begun).Call(t.Context(), "mail.fallbacks", keptScope, "mine", int64(1), int64(25000))
		} else {
			got, err = s.window(false, nil).CrewCall(t.Context(), "mail.fallbacks", int64(25000))
		}
		if err == nil {
			t.Errorf("alone %v: it is given %v", alone, got)
		}
		s.until("the jobs forgotten", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return len(s.h.jobs) == 0 })
	}
}

// TestAReportUnderAnOlderLease leaves the job's newer lease as it is, taken by the daemon or refused, and
// an older offer that comes late replaces no newer one: when the newer's holder goes, the next is given it.
func TestAReportUnderAnOlderLease(t *testing.T) {
	offer := func(lease string, tries int64) map[string]any {
		return map[string]any{"id": "j1", "lease": lease, "tries": tries}
	}
	for _, how := range []string{"refused", "taken", "an old offer"} {
		s, d, w := crewStage(t)
		ask := func(w *Window, due any) map[string]any {
			t.Helper()
			if due != nil {
				go func() { <-d.asking; d.due <- due }()
			}
			v, err := w.CrewCall(t.Context(), "mail.fallbacks", int64(25000))
			m, _ := v.(map[string]any)
			l, _ := m["jobs"].([]any)
			if err != nil || len(l) != 1 {
				t.Fatalf("%s: it is given %v, %v", how, v, err)
			}
			return l[0].(map[string]any)
		}
		ask(w, offer("one", 0))
		ask(w, offer("two", 1)) // the first lapsed
		if how == "an old offer" {
			ask(w, offer("one", 0))
		} else {
			d.set(func() { d.leaseLost = how == "refused" })
			if _, err := w.CrewCall(t.Context(), "mail.fallback_done", "j1", "one", "delivered"); (err != nil) != (how == "refused") {
				t.Fatalf("%s: the late report: %v", how, err)
			}
		}
		next := s.window(true, nil)
		if got := ask(next, nil); got["lease"] != "two" {
			t.Errorf("%s: the next is given %v", how, got)
		}
		d.set(func() { d.leaseLost = false })
		if _, err := next.CrewCall(t.Context(), "mail.fallback_done", "j1", "two", "delivered"); err != nil {
			t.Fatal(err)
		}
		s.h.mu.Lock()
		if len(s.h.jobs) != 0 {
			t.Errorf("%s: after its own report it is kept: %v", how, s.h.jobs)
		}
		s.h.mu.Unlock()
	}
}
