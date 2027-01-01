package sessionhost

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/crew/crewtest"
	"github.com/yongjohnlee80/autodoc/core/mail"
	"github.com/yongjohnlee80/golib/server/rpc"
)

// played is a daemon with the real crew module behind it, that a test takes away and brings back.
type played struct {
	m   *crew.Manager
	mem *crewtest.Mem

	mu        sync.Mutex
	up        bool
	done      chan struct{}
	protocol  int64
	store     string
	lose      int // so many answers are lost, after the daemon did what was asked
	claims    int
	session   map[string]any // the last report's
	history   []string       // the events kept, each once
	last      int64
	refuse    bool          // reports fail
	asked     []any         // the last crew.adopt or inbox.forward, as it came
	asking    chan struct{} // told of each mail.fallbacks
	due       chan any      // the job it answers
	leaseLost bool          // it refuses a fallback's report
	moved     bool          // the connection is another store's by the time of a call
}

func (d *played) CallStore(ctx context.Context, store, verb string, p ...any) (any, error) {
	d.mu.Lock()
	moved := d.moved || store != d.store
	d.mu.Unlock()
	if moved {
		return nil, errors.New("another store's daemon answers")
	}
	return d.Call(ctx, verb, p...)
}

func (d *played) set(fn func()) { d.mu.Lock(); defer d.mu.Unlock(); fn() }

func (d *played) down() {
	d.set(func() {
		if d.up {
			d.up = false
			close(d.done)
		}
	})
}
func (d *played) back() { d.set(func() { d.up = true }) }

func (d *played) Connect(context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.up {
		return errors.New("nobody answers")
	}
	d.done = make(chan struct{})
	return nil
}
func (d *played) Done() <-chan struct{} { d.mu.Lock(); defer d.mu.Unlock(); return d.done }
func (d *played) Protocol() int64       { d.mu.Lock(); defer d.mu.Unlock(); return d.protocol }
func (d *played) StoreID() string       { d.mu.Lock(); defer d.mu.Unlock(); return d.store }

func (d *played) Call(ctx context.Context, verb string, p ...any) (any, error) {
	d.mu.Lock()
	up, lose := d.up, d.lose > 0
	if lose {
		d.lose--
	}
	if verb == "crew.claim" {
		d.claims++
	}
	d.mu.Unlock()
	if !up {
		return nil, errors.New("the connection ended")
	}
	str := func(i int) string { s, _ := p[i].(string); return s }
	var epoch int64
	if len(p) > 2 {
		epoch, _ = p[2].(int64)
	}
	var out any
	var err error
	switch verb {
	case "crew.claim":
		var e int64
		e, err = d.m.ClaimKept(ctx, str(0), str(1), str(2))
		out = map[string]any{"epoch": e}
	case "crew.renew":
		err = d.m.Renew(ctx, str(0), str(1), epoch)
	case "crew.register":
		prompts, _ := p[8].(bool)
		var r crew.Registered
		r, err = d.m.Register(ctx, crew.Registration{Scope: str(0), Run: str(1), Epoch: epoch, Codename: str(3), Kind: str(4), Workspace: str(5), Instance: str(6), Secret: str(7), Prompts: prompts})
		out = map[string]any{"session": r.Session, "profile": r.Profile}
	case "crew.exit":
		err = d.m.Exit(ctx, str(0), str(1), epoch, str(3), str(4))
	case "mail.fallbacks": // it waits for a job, as the daemon does, whoever has gone meanwhile
		d.asking <- struct{}{}
		return map[string]any{"jobs": []any{<-d.due}}, nil
	case "session.report":
		var last int64
		d.set(func() {
			if d.refuse {
				err = errors.New("the store is unavailable")
				return
			}
			d.session, _ = p[0].(map[string]any)
			for _, e := range p[1].([]any) {
				m := e.(map[string]any)
				if no := m["no"].(int64); no > d.last {
					d.last = no
					who, _ := m["who"].(string)
					detail, _ := m["detail"].(string)
					d.history = append(d.history, strings.Join(strings.Fields(m["what"].(string)+" "+who+" "+detail), " "))
				}
			}
			last = d.last
		})
		out = map[string]any{"last": last}
	case "mail.fallback_done":
		out = map[string]any{}
		d.set(func() {
			if d.leaseLost {
				err = &rpc.Error{Code: mail.CodeLeaseLost, Message: "the lease is lost"}
			}
		})
	case "crew.adopt", "inbox.forward":
		d.set(func() { d.asked = append([]any{verb}, p...) })
	case "crew.release":
		err = d.m.Release(ctx, str(0), str(1), epoch)
	default:
		err = errors.New("no such verb: " + verb)
	}
	for is, code := range map[error]int64{crew.ErrStaleEpoch: crew.CodeStaleEpoch, crew.ErrScopeBusy: crew.CodeScopeBusy, crew.ErrBadCredential: crew.CodeBadCredential, crew.ErrInstanceReused: crew.CodeInstanceReused} {
		if errors.Is(err, is) {
			err = &rpc.Error{Code: code, Message: is.Error()}
		}
	}
	if lose {
		return nil, errors.New("the connection ended")
	}
	return out, err
}

const keptScope = "autodoc:s1"

func keeping(t *testing.T, d *played) (*keeper, func(string, func() bool)) {
	t.Helper()
	proc, _ := crew.ProcRef(os.Getpid())
	k := newKeeper(d, keptScope, "run-of-the-host", proc, nil)
	k.renew, k.again = 5*time.Millisecond, time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	over := make(chan struct{})
	go func() { k.keep(ctx); close(over) }()
	t.Cleanup(func() { cancel(); <-over })
	return k, func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("never: %s", what)
			}
		}
	}
}

func newPlayed() *played {
	mem := crewtest.NewMem(time.Now)
	return &played{m: crew.New(mem, crew.WithSessionEnder(&crewtest.Enders{})), mem: mem, asking: make(chan struct{}, 10), due: make(chan any), up: true, protocol: ReportsSince, store: "store-1"}
}

func (k *keeper) at(s CrewState) func() bool {
	return func() bool { k.mu.Lock(); defer k.mu.Unlock(); return k.state == s }
}

func (d *played) agent(t *testing.T, k *keeper, name string) string {
	t.Helper()
	k.mu.Lock()
	e := k.epoch
	k.mu.Unlock()
	r, err := d.m.Register(t.Context(), crew.Registration{Scope: keptScope, Run: k.run, Epoch: e, Codename: name, Kind: "claude", Instance: name, Secret: "0123456789abcdef0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	return r.Session
}

func (d *played) alive(t *testing.T, session string) bool {
	t.Helper()
	err := d.mem.Read(t.Context(), func(tx crew.Tx) error { _, err := d.m.GuardSession(tx, session); return err })
	return err == nil
}

// TestTheHostKeepsItsAgentsThroughADaemonThatGoes, one that is older for a while, and one of another store.
func TestTheHostKeepsItsAgentsThroughADaemonThatGoes(t *testing.T) {
	d := newPlayed()
	d.lose = 2 // the first claims are answered to nobody
	k, until := keeping(t, d)
	until("the scope held", k.at(CrewHeld))
	id := d.agent(t, k, "gold")
	for name, now := range map[string]struct{ away, back func() }{
		"it goes":       {d.down, d.back},
		"it is older":   {func() { d.set(func() { d.protocol = KeepsSince - 1 }) }, func() { d.set(func() { d.protocol = KeepsSince }) }},
		"another store": {func() { d.set(func() { d.store = "store-2" }) }, func() { d.set(func() { d.store = "store-1" }) }},
	} {
		now.away()
		until(name+": away", k.at(CrewAway))
		if _, err := k.call(t.Context(), "crew.exit", id, crew.EndedExit); !errors.Is(err, ErrCrewAway) {
			t.Errorf("%s: a call says %v", name, err)
		}
		now.back()
		until(name+": held again", k.at(CrewHeld))
		if !d.alive(t, id) {
			t.Fatalf("%s: the agent's session ended", name)
		}
	}
	d.set(func() {
		if d.claims != 3 {
			t.Errorf("the scope was claimed %d times, two of them unanswered", d.claims)
		}
	})
}

// TestWhatTheUserLetGo is not taken back, let go while the host was connected or while it was not.
func TestWhatTheUserLetGo(t *testing.T) {
	for _, connected := range []bool{true, false} {
		d := newPlayed()
		k, until := keeping(t, d)
		until("the scope held", k.at(CrewHeld))
		id := d.agent(t, k, "gold")
		if !connected {
			d.down()
			until("away", k.at(CrewAway))
		}
		if err := d.m.LetGo(t.Context(), keptScope, 1); err != nil {
			t.Fatal(err)
		}
		d.back()
		until("lost", k.at(CrewLost))
		time.Sleep(20 * time.Millisecond)
		if kept, err := d.m.Keeps(t.Context()); err != nil || len(kept) != 0 {
			t.Errorf("connected %v: the host took it back: %+v, %v", connected, kept, err)
		}
		if d.alive(t, id) {
			t.Error("the agent's session lives on")
		}
		if _, err := k.call(t.Context(), "crew.exit", id, crew.EndedExit); !errors.Is(err, ErrCrewLost) {
			t.Errorf("a call says %v", err)
		}
	}
}

// TestAnAgentThatEndsWhileTheDaemonIsAway is told to it once it is back, though an answer is lost.
func TestAnAgentThatEndsWhileTheDaemonIsAway(t *testing.T) {
	d := newPlayed()
	k, until := keeping(t, d)
	until("the scope held", k.at(CrewHeld))
	gone, stays := d.agent(t, k, "gold"), d.agent(t, k, "vision")
	d.down()
	until("away", k.at(CrewAway))
	k.ended(gone, crew.EndedExit)
	d.set(func() { d.lose = 3 })
	d.back()
	until("the end told", func() bool { return !d.alive(t, gone) })
	until("nothing owed", func() bool { k.mu.Lock(); defer k.mu.Unlock(); return len(k.owed) == 0 })
	if !d.alive(t, stays) {
		t.Error("another agent's session ended too")
	}
	if err := k.release(t.Context()); err != nil {
		t.Error(err)
	}
	if kept, err := d.m.Keeps(t.Context()); err != nil || len(kept) != 0 {
		t.Errorf("after the release it is kept: %+v, %v", kept, err)
	}
}

// TestASessionWithoutACrew claims no scope, and asks nothing of the crew; what happens in it is told to the
// first daemon that keeps sessions, and to no other store's. That it has no crew is not found otherwise later.
func TestASessionWithoutACrew(t *testing.T) {
	d := newPlayed()
	if h := New(Options{Daemon: d, NoCrew: true}); h.crew.is() != (Crew{}) {
		t.Errorf("a session made without a crew has %+v", h.crew.is())
	}
	d.protocol, d.store = ReportsSince-1, "too-old"
	told := 0
	j := newJournal("", record{ID: "a", Product: "stand-in"})
	k := newKeeper(d, "", "run", "", func(Crew) { told++ })
	k.state = CrewNone
	k.renew, k.again, k.journal, j.wake = 5*time.Millisecond, 2*time.Millisecond, j, k.poke
	ctx, cancel := context.WithCancel(t.Context())
	over := make(chan struct{})
	go func() { defer close(over); k.keep(ctx) }()
	defer func() { cancel(); <-over }()
	until := func(what string, is func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !is(); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("not %s; kept %v", what, d.kept())
			}
		}
	}
	j.tell(Facts{Name: "greeter"})
	j.add("terminal_started", "a shell", "")
	time.Sleep(30 * time.Millisecond)
	if n := len(d.kept()); n != 0 {
		t.Errorf("a daemon that keeps no sessions was told of %d events", n)
	}
	d.set(func() { d.protocol, d.store = ReportsSince, "store-1" })
	until("told", func() bool { return len(d.kept()) == 1 })
	d.set(func() { d.store = "store-2" })
	j.add("terminal_ended", "a shell", "")
	time.Sleep(30 * time.Millisecond)
	if n := len(d.kept()); n != 1 {
		t.Errorf("another store's daemon was told: %v", d.kept())
	}
	d.down()
	d.set(func() { d.store = "store-1" })
	d.back()
	until("told once its own is back", func() bool { return len(d.kept()) == 2 })
	for _, verb := range []string{"crew.register", "crew.exit"} {
		if _, err := k.call(t.Context(), verb, "x"); !errors.Is(err, ErrNoCrew) {
			t.Errorf("%s: %v", verb, err)
		}
	}
	if err := k.sure(t.Context()); !errors.Is(err, ErrNoCrew) {
		t.Errorf("whether its scope is its own: %v", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.claims != 0 || k.is() != (Crew{}) || told != 0 {
		t.Errorf("%d claims, the crew is %+v, told of %d changes", d.claims, k.is(), told)
	}
}

// TestASessionClaimsAScopeThatIsFree, the oldest listed one, as a window does: the next session has it again,
// two at once have two, and a claim whose answer was lost is the same one.
func TestASessionClaimsAScopeThatIsFree(t *testing.T) {
	d := newPlayed()
	proc, _ := crew.ProcRef(os.Getpid())
	listed := []string{"autodoc:old", "autodoc:new"}
	begin := func() (*stage, *Window, func() string) {
		s := newStage(t, Options{Daemon: d, Proc: proc, Scopes: func() (out []string) { d.set(func() { out = slices.Clone(listed) }); return }, Claimed: func(scope string) {
			d.set(func() {
				if !slices.Contains(listed, scope) {
					listed = append(listed, scope)
				}
			})
		}}, func(h *Host) { h.crew.again = time.Millisecond })
		w := s.window(false, nil)
		s.until("the crew held", func() bool { return w.Crew().State == CrewHeld })
		return s, w, func() string { return w.Crew().Scope }
	}
	d.set(func() { d.lose = 1 })
	one, first, scope := begin()
	if scope() != "autodoc:old" {
		t.Errorf("the first has %s", scope())
	}
	_, second, scope := begin()
	if scope() != "autodoc:new" {
		t.Errorf("the second, beside it, has %s", scope())
	}
	_, third, scope := begin()
	made := scope()
	if made == "" || made == "autodoc:old" || made == "autodoc:new" || !strings.HasPrefix(made, "autodoc:") || !slices.Contains(listed, made) {
		t.Errorf("the third has %q, listed are %v", made, listed)
	}
	first.End()
	one.wait("the first's end", one.over)
	_, next, scope := begin()
	if scope() != "autodoc:old" {
		t.Errorf("the next one, after the first, has %s", scope())
	}
	for _, w := range []*Window{second, third, next} {
		w.End()
	}
}
