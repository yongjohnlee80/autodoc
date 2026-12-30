package client

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// A SESSION THAT IS TOLD ITS DAEMON (UseFinder). A program that runs on another program's daemon
// asks that program where the daemon is, and takes a connection only when the hello on it names
// the daemon it was told of.

const testStore = "store-1"

// storeRun is a daemon of this build's protocol at sock that is the run instance and serves store.
func storeRun(t *testing.T, sock, instance, store string) *runDaemon {
	t.Helper()
	return startRunSaying(t, sock, rpc.Protocol, rpc.Protocol, instance, map[string]any{"store_id": store})
}

// finder answers a session's finds from a list, the last one again once the list is spent, and
// counts them.
type finder struct {
	answers []Found
	finds   atomic.Int32
}

func (f *finder) find(context.Context) (Found, error) {
	n := int(f.finds.Add(1)) - 1
	return f.answers[min(n, len(f.answers)-1)], nil
}

func found(sock, instance, store string) Found {
	return Found{Address: sock, StoreID: store, Instance: instance}
}

// foundSession is a product's session: its own name, held to this build's protocol, its daemon
// named by f. window bounds its Connect.
func foundSession(t *testing.T, f func(context.Context) (Found, error), window time.Duration) *Session {
	t.Helper()
	s := NewSession("", nil).As("standin").UseFinder(f).NoOlder()
	s.SetProbeWindow(window)
	t.Cleanup(s.Close)
	return s
}

// TestAFinderSessionTakesTheDaemonItWasToldOf: the session dials where the finder points and is
// the daemon's client once that daemon's hello names the run and the store the finder named. It
// starts no daemon of its own.
func TestAFinderSessionTakesTheDaemonItWasToldOf(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	storeRun(t, sock, "run-a", testStore)
	f := &finder{answers: []Found{found(sock, "run-a", testStore)}}
	s := foundSession(t, f.find, 10*time.Second)
	if err := s.Connect(within(t)); err != nil {
		t.Fatalf("connecting to the daemon the finder named: %v", err)
	}
	if s.Instance() != "run-a" || s.StoreID() != testStore || s.Address() != sock {
		t.Errorf("connected to run %q of store %q at %s; want run-a of %s at %s", s.Instance(), s.StoreID(), s.Address(), testStore, sock)
	}
	if s.CanSpawn() {
		t.Error("a session with a finder says it starts daemons")
	}
	if n := f.finds.Load(); n != 1 {
		t.Errorf("the finder was asked %d times for a daemon that answered at once, want once", n)
	}
}

// TestAHelloFromAnotherDaemonGivesNoSession: what answers where the finder pointed is not what the
// finder named: another run, another store, or a daemon the finder could not tell from another
// (no instance, on either side or on both). None gives a session, however often the dial succeeds
// and the hello is admitted: the rounds spend the one deadline and end as a *ConnectError.
func TestAHelloFromAnotherDaemonGivesNoSession(t *testing.T) {
	for name, c := range map[string]struct {
		says  string // the run the daemon's hello names
		named func(sock string) Found
	}{
		"another run":    {"run-a", func(sock string) Found { return found(sock, "run-b", testStore) }},
		"another store":  {"run-a", func(sock string) Found { return found(sock, "run-a", "store-2") }},
		"another engine": {"run-a", func(sock string) Found { f := found(sock, "run-a", testStore); f.Engine = "postgres"; return f }},
		"another schema": {"run-a", func(sock string) Found { f := found(sock, "run-a", testStore); f.Schema = "other"; return f }},
		"no run named":   {"run-a", func(sock string) Found { return found(sock, "", testStore) }},
		"no run said":    {"", func(sock string) Found { return found(sock, "run-a", testStore) }},
		"no run at all":  {"", func(sock string) Found { return found(sock, "", testStore) }},
	} {
		t.Run(name, func(t *testing.T) {
			sock := ipc.ScratchAddr(shortDir(t), "s.sock")
			d := storeRun(t, sock, c.says, testStore)
			f := &finder{answers: []Found{c.named(sock)}}
			const window = 700 * time.Millisecond
			s := foundSession(t, f.find, window)
			began := time.Now()
			err := s.Connect(within(t))
			took := time.Since(began)
			var ce *ConnectError
			if !errors.As(err, &ce) || !errors.Is(err, errNotTheDaemonFound) {
				t.Fatalf("a daemon that is not the one found: %v, want a ConnectError saying so", err)
			}
			if took < window || took > window+5*time.Second {
				t.Errorf("the connect took %s, want the one deadline of %s", took, window)
			}
			if h, n := d.hellos.Load(), f.finds.Load(); h < 2 || n < 2 {
				t.Errorf("%d hellos over %d finds, want the rounds to go on until the deadline", h, n)
			}
			if s.Instance() != "" || s.Stale() != nil {
				t.Errorf("no session was to be had, yet instance %q, stale %+v", s.Instance(), s.Stale())
			}
			if n := d.shutdowns.Load(); n != 0 || !d.runs() {
				t.Errorf("the daemon was sent %d shutdowns (serving: %v), want it left alone", n, d.runs())
			}
		})
	}
}

// TestOneChangeOfDaemonRecoversAtTheNextFind: the daemon the finder named is replaced before the
// hello. That round gives no session; the next find names the daemon there now, and the session is
// its client. The same holds across a reconnect: at the same address, and at another.
func TestOneChangeOfDaemonRecoversAtTheNextFind(t *testing.T) {
	dir := shortDir(t)
	sock, elsewhere := ipc.ScratchAddr(dir, "s.sock"), ipc.ScratchAddr(dir, "t.sock")
	b := storeRun(t, sock, "run-b", testStore)
	f := &finder{answers: []Found{found(sock, "run-a", testStore), found(sock, "run-b", testStore)}}
	s := foundSession(t, f.find, 20*time.Second)
	ctx := within(t)
	if err := s.Connect(ctx); err != nil {
		t.Fatalf("connecting after one change of daemon: %v", err)
	}
	if s.Instance() != "run-b" || f.finds.Load() != 2 {
		t.Fatalf("connected to %q after %d finds, want run-b at the second", s.Instance(), f.finds.Load())
	}
	first := s.Gen()

	// replaced at the same address
	b.end()
	storeRun(t, sock, "run-c", testStore)
	f.answers = append(f.answers, found(sock, "run-c", testStore))
	if err := s.Connect(ctx); err != nil || s.Instance() != "run-c" || s.Gen() == first {
		t.Fatalf("after the daemon was replaced on its socket: %v, run %q, generation %d (was %d); want run-c on a new one", err, s.Instance(), s.Gen(), first)
	}

	// and found at another
	storeRun(t, elsewhere, "run-d", testStore)
	f.answers = append(f.answers, found(elsewhere, "run-d", testStore))
	if err := s.Connect(ctx); err != nil || s.Instance() != "run-d" || s.Address() != elsewhere {
		t.Fatalf("after the daemon was found elsewhere: %v, run %q at %s; want run-d at %s", err, s.Instance(), s.Address(), elsewhere)
	}
}

// TestARefusedHelloKeepsTheRunFoundOrNothing: a daemon refuses this build's protocol, and a probe
// on a new connection says who refused.
//   - The very run that was found, older: a mismatch, kept as Stale with its run, which a restart
//     may name.
//   - The very run that was found, and not older (it no longer serves this build's protocol): a
//     mismatch with nothing kept, since no restart of a newer daemon helps.
//   - Another run than the one found: nothing is kept and no mismatch is said, since the daemon
//     there now was never asked about; the rounds go on to the deadline.
//   - A daemon that names no run, found with none: a mismatch with nothing kept, so no restart of
//     it can be offered.
//
// The hello is never said again at the daemon's protocol: each daemon hears hellos at this
// build's alone.
func TestARefusedHelloKeepsTheRunFoundOrNothing(t *testing.T) {
	for _, c := range []struct {
		name            string
		low, proto      int64
		says, named     string
		mismatch, stale bool
	}{
		{"the run found, older", rpc.Protocol - 1, rpc.Protocol - 1, "run-a", "run-a", true, true},
		{"the run found, past this build", rpc.Protocol + 1, rpc.Protocol + 1, "run-a", "run-a", true, false},
		{"another run than the one found", rpc.Protocol - 1, rpc.Protocol - 1, "run-b", "run-a", false, false},
		{"a daemon that names no run", rpc.Protocol - 1, rpc.Protocol - 1, "", "", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			sock := ipc.ScratchAddr(shortDir(t), "s.sock")
			d := startRunSaying(t, sock, c.low, c.proto, c.says, map[string]any{"store_id": testStore})
			f := &finder{answers: []Found{found(sock, c.named, testStore)}}
			s := foundSession(t, f.find, 700*time.Millisecond)
			err := s.Connect(within(t))
			var mismatch *MismatchError
			var ce *ConnectError
			switch {
			case c.mismatch && (!errors.As(err, &mismatch) || mismatch.Server != c.proto || mismatch.Client != rpc.Protocol):
				t.Fatalf("connect: %v, want a mismatch naming protocol %d", err, c.proto)
			case !c.mismatch && !errors.As(err, &ce):
				t.Fatalf("connect: %v, want the deadline's ConnectError and no mismatch", err)
			}
			old := s.Stale()
			switch {
			case c.stale && (old == nil || old.Instance != c.says || old.Protocol != c.proto):
				t.Errorf("stale = %+v, want run %s at protocol %d", old, c.says, c.proto)
			case !c.stale && old != nil:
				t.Errorf("stale = %+v, want none kept", old)
			}
			if s.Instance() != "" {
				t.Errorf("a refused session says it is connected to %q", s.Instance())
			}
			if n := d.shutdowns.Load(); n != 0 {
				t.Errorf("the daemon was sent %d shutdowns, want none", n)
			}
		})
	}
}

// TestAStaleDaemonOfAnEarlierConnectIsDropped: the older daemon one Connect kept is not the next
// Connect's. With nothing answering by then, the connect fails and nothing is stale, so no restart
// is offered of a daemon that is gone; with a daemon that admits this build there, the session is
// its client.
func TestAStaleDaemonOfAnEarlierConnectIsDropped(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	old := startRunSaying(t, sock, rpc.Protocol-1, rpc.Protocol-1, "run-a", map[string]any{"store_id": testStore})
	f := &finder{answers: []Found{found(sock, "run-a", testStore), found(sock, "run-b", testStore)}}
	s := foundSession(t, f.find, 20*time.Second)
	ctx := within(t)
	var mismatch *MismatchError
	if err := s.Connect(ctx); !errors.As(err, &mismatch) || s.Stale() == nil {
		t.Fatalf("an older daemon: %v, stale %+v; want a mismatch kept as stale", err, s.Stale())
	}
	old.end()
	s.SetProbeWindow(400 * time.Millisecond)
	var ce *ConnectError
	if err := s.Connect(ctx); !errors.As(err, &ce) || s.Stale() != nil {
		t.Fatalf("with the older daemon gone and nothing in its place: %v, stale %+v; want a ConnectError and nothing stale", err, s.Stale())
	}
	s.SetProbeWindow(20 * time.Second)
	storeRun(t, sock, "run-b", testStore)
	if err := s.Connect(ctx); err != nil || s.Stale() != nil || s.Instance() != "run-b" {
		t.Fatalf("after the older daemon was replaced: %v, stale %+v, run %q; want run-b and nothing stale", err, s.Stale(), s.Instance())
	}
}

// TestADaemonOneProtocolNewerIsUsed: a session held to this build's protocol is refused by an
// older daemon, never by a newer one that still serves it: the two programs' versions may differ
// in that direction.
func TestADaemonOneProtocolNewerIsUsed(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	startRunSaying(t, sock, rpc.MinProtocol, rpc.Protocol+1, "run-a", map[string]any{"store_id": testStore})
	f := &finder{answers: []Found{found(sock, "run-a", testStore)}}
	s := foundSession(t, f.find, 10*time.Second)
	if err := s.Connect(within(t)); err != nil {
		t.Fatalf("a daemon one protocol newer that serves this build's: %v", err)
	}
	if s.Instance() != "run-a" || s.Stale() != nil {
		t.Errorf("connected to %q, stale %+v; want run-a and nothing stale", s.Instance(), s.Stale())
	}
}

// TestNoOlderRefusesAnOlderDaemonWithoutAFinderToo: held to this build's protocol, a session that
// is not the TUI's gets a mismatch from a daemon one protocol older, kept as Stale, where without
// the hold it is served at that daemon's protocol (TestAClientSurvivesAnOlderDaemon).
func TestNoOlderRefusesAnOlderDaemonWithoutAFinderToo(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	d := startRun(t, sock, rpc.Protocol-1, "run-a")
	s := NewSession(sock, nil).As("standin").NoOlder()
	t.Cleanup(s.Close)
	var mismatch *MismatchError
	if err := s.Connect(within(t)); !errors.As(err, &mismatch) || mismatch.Server != rpc.Protocol-1 {
		t.Fatalf("a session held to this build's protocol, to an older daemon: %v, want a mismatch", err)
	}
	if old := s.Stale(); old == nil || old.Instance != "run-a" {
		t.Errorf("stale = %+v, want the older run kept", old)
	}
	if n := d.hellos.Load(); n != 1 {
		t.Errorf("the older daemon heard %d hellos that declared a protocol, want the one it refused", n)
	}
}

// TestTheFindersErrorEndsTheConnectWhole: the finder cannot name a daemon, and says why. That is
// the other program's answer, so Connect ends with it at once, as it is, and asks no more.
func TestTheFindersErrorEndsTheConnectWhole(t *testing.T) {
	why := errors.New("autodoc is not installed: see the install guide")
	var finds atomic.Int32
	s := foundSession(t, func(context.Context) (Found, error) { finds.Add(1); return Found{}, why }, 10*time.Second)
	began := time.Now()
	err := s.Connect(within(t))
	if err != why {
		t.Fatalf("connect: %v, want the finder's own error", err)
	}
	if took, n := time.Since(began), finds.Load(); took > 2*time.Second || n != 1 {
		t.Errorf("the connect took %s over %d finds, want it ended at the first", took, n)
	}
}

// TestACancelledConnectEndsTheFind: the caller gives up while the finder is at work. The finder's
// context ends, which is what stops the program it runs, and Connect answers the cancellation, not
// a deadline of its own.
func TestACancelledConnectEndsTheFind(t *testing.T) {
	finding, ended := make(chan struct{}), make(chan struct{})
	s := foundSession(t, func(ctx context.Context) (Found, error) {
		close(finding)
		<-ctx.Done()
		close(ended)
		return Found{}, ctx.Err()
	}, time.Minute)
	ctx, cancel := context.WithCancel(within(t))
	done := make(chan error, 1)
	go func() { done <- s.Connect(ctx) }()
	<-finding
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("a cancelled connect: %v, want the cancellation", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a cancelled connect did not end")
	}
	select {
	case <-ended:
	default:
		t.Error("the finder was not told its find was over")
	}
}

// TestAFinderThatOutlastsTheDeadlineEndsAsAConnectError: the session's own deadline ends a find
// that is still at work, and the answer is the deadline's, with what the finder said.
func TestAFinderThatOutlastsTheDeadlineEndsAsAConnectError(t *testing.T) {
	s := foundSession(t, func(ctx context.Context) (Found, error) {
		<-ctx.Done()
		return Found{}, ctx.Err()
	}, 300*time.Millisecond)
	var ce *ConnectError
	if err := s.Connect(within(t)); !errors.As(err, &ce) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a find that outlasts the deadline: %v, want a ConnectError holding the deadline", err)
	}
}

// TestAFinderSessionRefusesAnotherUsersDaemon: a socket another user's process listens on (played:
// ipc.PlayUser) ends the connect at once, with no further find.
func TestAFinderSessionRefusesAnotherUsersDaemon(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no peer credentials on " + runtime.GOOS)
	}
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	storeRun(t, sock, "run-a", testStore)
	restore := ipc.PlayUser(os.Getuid() + 1)
	defer restore()
	f := &finder{answers: []Found{found(sock, "run-a", testStore)}}
	s := foundSession(t, f.find, 10*time.Second)
	began := time.Now()
	if err := s.Connect(within(t)); !errors.Is(err, ipc.ErrOtherUser) {
		t.Fatalf("another user's daemon: %v, want ErrOtherUser", err)
	}
	if took, n := time.Since(began), f.finds.Load(); took > 2*time.Second || n != 1 {
		t.Errorf("the refusal took %s over %d finds; want it at once, after the one", took, n)
	}
}

// TestNothingAnsweringWhereTheFinderPointsEndsAtTheDeadline: the finder names a daemon that is not
// there (it has just gone). Each round finds again; with none ever answering, the connect ends at
// the one deadline with the last dial's error.
func TestNothingAnsweringWhereTheFinderPointsEndsAtTheDeadline(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	f := &finder{answers: []Found{found(sock, "run-a", testStore)}}
	s := foundSession(t, f.find, 500*time.Millisecond)
	var ce *ConnectError
	if err := s.Connect(within(t)); !errors.As(err, &ce) || ce.Last == nil || ce.Addr != sock {
		t.Fatalf("nothing answering: %v, want a ConnectError for %s with the dial's error", err, sock)
	}
	if n := f.finds.Load(); n < 2 {
		t.Errorf("the finder was asked %d times, want again each round", n)
	}
}

// TestEachConnectionGivenUpIsClosed: a round that gives no session leaves no connection behind:
// one whose hello named another daemon, one whose hello was refused, and the probe that followed
// it. Counted at the daemon: every connection it accepted has ended once the connect has, and
// after a connect that succeeds exactly the session's own is open.
func TestEachConnectionGivenUpIsClosed(t *testing.T) {
	settles := func(t *testing.T, d *runDaemon, want int32) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); d.open() != want; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the daemon has %d connections open of the %d it accepted, want %d", d.open(), d.opened.Load(), want)
			}
		}
	}
	t.Run("a hello from another run", func(t *testing.T) {
		sock := ipc.ScratchAddr(shortDir(t), "s.sock")
		d := storeRun(t, sock, "run-a", testStore)
		f := &finder{answers: []Found{found(sock, "run-b", testStore)}}
		s := foundSession(t, f.find, 500*time.Millisecond)
		var ce *ConnectError
		if err := s.Connect(within(t)); !errors.As(err, &ce) {
			t.Fatalf("connect: %v, want the deadline", err)
		}
		if n := d.opened.Load(); n < 2 {
			t.Fatalf("the daemon accepted %d connections, want one a round", n)
		}
		settles(t, d, 0)
	})
	t.Run("a refused hello and its probe", func(t *testing.T) {
		sock := ipc.ScratchAddr(shortDir(t), "s.sock")
		d := startRunSaying(t, sock, rpc.Protocol-1, rpc.Protocol-1, "run-a", map[string]any{"store_id": testStore})
		f := &finder{answers: []Found{found(sock, "run-a", testStore)}}
		s := foundSession(t, f.find, 10*time.Second)
		var mismatch *MismatchError
		if err := s.Connect(within(t)); !errors.As(err, &mismatch) {
			t.Fatalf("connect: %v, want a mismatch", err)
		}
		if n := d.opened.Load(); n != 2 {
			t.Errorf("the daemon accepted %d connections, want the hello's and the probe's", n)
		}
		settles(t, d, 0)
	})
	t.Run("a round that failed before the one that connects", func(t *testing.T) {
		sock := ipc.ScratchAddr(shortDir(t), "s.sock")
		d := storeRun(t, sock, "run-a", testStore)
		f := &finder{answers: []Found{found(sock, "run-b", testStore), found(sock, "run-a", testStore)}}
		s := foundSession(t, f.find, 20*time.Second)
		if err := s.Connect(within(t)); err != nil {
			t.Fatal(err)
		}
		settles(t, d, 1)
		s.Close()
		settles(t, d, 0)
	})
}

// TestAStepTheDeadlineCutsShortIsNotTheReason: one round finds another daemon than the one named,
// and the next reaches a socket that accepts and never answers its hello. The deadline ends that
// hello: the connect ends as a *ConnectError, not as a failed hello, and says what the whole round
// before it found.
func TestAStepTheDeadlineCutsShortIsNotTheReason(t *testing.T) {
	dir := shortDir(t)
	sock, silent := ipc.ScratchAddr(dir, "s.sock"), ipc.ScratchAddr(dir, "t.sock")
	storeRun(t, sock, "run-a", testStore)
	ln, err := ipc.Listen(silent, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	reached := make(chan struct{}, 8)
	accepting := make(chan struct{})
	go func() {
		defer close(accepting)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // held open, unanswered, until the listener ends
			reached <- struct{}{}
		}
	}()
	t.Cleanup(func() { _ = ln.Close(); <-accepting })
	f := &finder{answers: []Found{found(sock, "run-b", testStore), found(silent, "run-b", testStore)}}
	s := foundSession(t, f.find, 1500*time.Millisecond)
	err = s.Connect(within(t))
	var ce *ConnectError
	if !errors.As(err, &ce) || !errors.Is(err, errNotTheDaemonFound) {
		t.Fatalf("a hello the deadline cut short: %v, want a ConnectError saying what the round before found", err)
	}
	select {
	case <-reached:
	default:
		t.Error("the silent socket was never reached: the cell did not test the cut")
	}
}

// TestAFinderReplacesASpawnAndHandoffs: a session given a spawn and a state directory as well, in
// either order, starts no daemon, says it starts none, and neither writes nor heeds a handoff.
func TestAFinderReplacesASpawnAndHandoffs(t *testing.T) {
	for name, build := range map[string]func(s *Session, find func(context.Context) (Found, error), state string) *Session{
		"the finder last": func(s *Session, find func(context.Context) (Found, error), state string) *Session {
			return s.UseHandoffs(state).UseFinder(find)
		},
		"the finder first": func(s *Session, find func(context.Context) (Found, error), state string) *Session {
			return s.UseFinder(find).UseHandoffs(state)
		},
	} {
		t.Run(name, func(t *testing.T) {
			sock, state := ipc.ScratchAddr(shortDir(t), "s.sock"), t.TempDir()
			f := &finder{answers: []Found{found(sock, "run-a", testStore)}}
			spawned := false
			s := build(NewSession(sock, func() (string, error) { spawned = true; return "", nil }).As("standin"), f.find, state)
			s.SetProbeWindow(400 * time.Millisecond)
			t.Cleanup(s.Close)
			if s.CanSpawn() {
				t.Error("a session with a finder says it starts daemons")
			}
			var ce *ConnectError
			if err := s.Connect(within(t)); !errors.As(err, &ce) || spawned {
				t.Errorf("with nothing answering: %v, spawned %v; want the deadline and no spawn", err, spawned)
			}
			if err := s.WriteHandoff(); err != nil || HasHandoff(state, sock) {
				t.Errorf("a handoff: %v, written %v; want none written", err, HasHandoff(state, sock))
			}
		})
	}
}

// TestAnotherUsersDaemonAtTheProbeEndsTheConnect: the hello is refused for its protocol, and by the
// probe's dial another user's process holds the socket (played: ipc.PlayUser). That ends the
// connect, as it does at the first dial.
func TestAnotherUsersDaemonAtTheProbeEndsTheConnect(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no peer credentials on " + runtime.GOOS)
	}
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	startRunSaying(t, sock, rpc.Protocol-1, rpc.Protocol-1, "run-a", map[string]any{"store_id": testStore})
	s := foundSession(t, (&finder{}).find, 10*time.Second)
	s.setAddr(sock)
	ctx := within(t)
	cli, err := s.dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Call(ctx, "sys.hello", map[string]any{}); err != nil { // accepted as this user's by now
		t.Fatal(err)
	}
	restore := ipc.PlayUser(os.Getuid() + 1)
	defer restore()
	if taken, again, err := s.helloFound(ctx, cli, found(sock, "run-a", testStore)); taken || !errors.Is(err, ipc.ErrOtherUser) {
		t.Fatalf("another user's process at the probe: taken %v, again %v, %v; want ErrOtherUser to end the connect", taken, again, err)
	}
}
