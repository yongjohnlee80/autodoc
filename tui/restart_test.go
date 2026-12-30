package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// TestTheHostsWaitEndsWithItsContext: the Host's wait for a stopped daemon gives up with its
// context, the process running on.
func TestTheHostsWaitEndsWithItsContext(t *testing.T) {
	long := exec.Command("sleep", "30")
	if err := long.Start(); err != nil {
		t.Skip("no sleep(1):", err)
	}
	defer func() { _ = long.Process.Kill(); _ = long.Wait() }()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if awaitExit(ctx, int64(long.Process.Pid)) {
		t.Fatal("the Host's wait saw a running process gone")
	}
}

// A RESTART STOPS THE BACKEND ITS QUESTION SHOWED, OR NONE. A question keeps the run it was asked
// about (restartTarget): a daemon that took that run's place while the question was open is never
// the one stopped.

// restartSock is a socket in a short folder of its own, removed with the test.
func restartSock(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "adr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return ipc.ScratchAddr(dir, "s.sock")
}

// TestARestartAskedOfOneBackendStopsNoOther: System › Restart backend… asks about the connected
// backend. That backend goes while the question is open, and the TUI connects to the one started in
// its place. Yes then stops nothing: the second backend serves on, the handoff written for the
// restart is taken back, and the user is told the backend is another by now.
func TestARestartAskedOfOneBackendStopsNoOther(t *testing.T) {
	t.Parallel()
	sock := restartSock(t)
	notes := map[string][]string{"kb": {"a.md", "a\n"}}
	first := startDaemonWith(t, sock, notes, daemonOpts{version: "v1"})
	var spawns atomic.Int32
	var second atomic.Pointer[daemon]
	state := t.TempDir()
	sess := NewSession(sock, func() (string, error) {
		if spawns.Add(1) > 1 {
			return "", errors.New("spawned already")
		}
		second.Store(startDaemonWith(t, sock, notes, daemonOpts{version: "v2"}))
		return "", nil
	}).UseHandoffs(state)
	r := runTUI(t, sess, Options{Installed: func() (string, error) { return "v2", nil }})
	r.ready(t)
	asked := onLoop(r, r.h.connectedTarget)
	if asked.instance == "" || asked.gen == 0 || asked.version != "v1" {
		t.Fatalf("the connected backend as a question would show it: %+v", asked)
	}
	r.h.p.Post(r.h.startRestart)
	r.s.WaitFor(t, "the question about the first backend", func(sc string) bool {
		return strings.Contains(flat(sc), "Restart the backend (autodoc v1)?")
	})
	// the backend the question names goes, as a kill would take it, and the reconnect starts the next
	first.stop()
	r.waitWithin(t, "the connection to the second backend", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.connected && r.h.session.Version() == "v2" })
	})
	now := onLoop(r, r.h.connectedTarget)
	if now.instance == asked.instance || now.gen == asked.gen {
		t.Fatalf("the second backend is %+v, the first was %+v: want another run on another connection", now, asked)
	}
	r.keys(t, key('y'))
	r.waitKept(t, "restart: the backend is another by now, so nothing was stopped")
	d := second.Load()
	select {
	case <-d.stopped:
		t.Fatal("the second backend, which the question never showed, was stopped")
	default:
	}
	if client.HasHandoff(state, sock) {
		t.Error("a restart that stopped nothing left its handoff")
	}
	still := onLoop(r, r.h.connectedTarget)
	if still != now {
		t.Errorf("after the answer the TUI is on %+v, want the second backend %+v still", still, now)
	}
	if n := spawns.Load(); n != 1 {
		t.Errorf("%d backends spawned, want the one that replaced the first", n)
	}
	if pid, from := onLoop(r, func() int64 { return r.h.restartPID }), onLoop(r, func() string { return r.h.restartFrom }); pid != 0 || from != "" {
		t.Errorf("a restart that stopped nothing left a restart under way (pid %d, from %q)", pid, from)
	}
}

// TestRestartNowStopsNoOlderBackendButTheOneItShowed: the mismatch dialog shows an older backend
// and offers to restart it. That backend is replaced on its socket by another older one, unseen by
// this TUI, before Restart Now. The replacement is sent no shutdown and the handoff is taken back.
// The TUI then starts from the connect again, finds the replacement, and asks about it in its own
// turn: that restart stops it and starts the installed backend.
func TestRestartNowStopsNoOlderBackendButTheOneItShowed(t *testing.T) {
	t.Parallel()
	sock := restartSock(t)
	shown := otherDaemonAs(t, sock, rpc.Protocol-1, "run-shown")
	var spawns atomic.Int32
	state := t.TempDir()
	sess := NewSession(sock, func() (string, error) {
		if spawns.Add(1) > 1 {
			return "", errors.New("spawned already")
		}
		startDaemonWith(t, sock, map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{version: "v2"})
		return "", nil
	}).UseHandoffs(state)
	r := runTUI(t, sess, Options{})
	r.s.WaitFor(t, "the mismatch dialog", func(sc string) bool {
		return strings.Contains(sc, "backend version mismatch") && strings.Contains(sc, "Restart Now")
	})
	if got := onLoop(r, func() restartTarget { return r.h.mismatchTarget }); got.instance != "run-shown" || got.gen != 0 {
		t.Fatalf("the dialog's target = %+v, want the older backend it shows", got)
	}
	shown.end()
	other := otherDaemonAs(t, sock, rpc.Protocol-1, "run-other")
	onLoop(r, func() bool {
		r.h.awaitExit = func(ctx context.Context, _ int64) bool {
			select {
			case <-other.stopped:
				return true
			case <-ctx.Done():
				return false
			}
		}
		return true
	})
	r.h.p.Post(r.h.restartMismatch)
	r.waitKept(t, "restart: the backend is another by now, so nothing was stopped")
	if n := other.shutdowns.Load(); n != 0 {
		t.Fatalf("the replacement was sent %d shutdowns for a restart asked of another run, want none", n)
	}
	if n := shown.shutdowns.Load(); n != 0 {
		t.Errorf("the backend shown, gone before the answer, counted %d shutdowns", n)
	}
	if n := spawns.Load(); n != 0 {
		t.Errorf("%d backends spawned with the replacement still serving, want none", n)
	}
	// the connect that follows finds the replacement, older too, and the dialog is about it now
	r.waitWithin(t, "the dialog about the replacement", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.mismatchOpen && r.h.mismatchTarget.instance == "run-other" })
	})
	if client.HasHandoff(state, sock) {
		t.Error("a restart that stopped nothing left its handoff")
	}
	r.s.WaitFor(t, "a restart offered of the replacement", func(sc string) bool { return strings.Contains(sc, "Restart Now") })
	r.h.p.Post(r.h.restartMismatch)
	r.s.WaitForText(t, fmt.Sprintf("backend restarted: autodoc v-p%d → v2", rpc.Protocol-1))
	if n := other.shutdowns.Load(); n != 1 {
		t.Errorf("the replacement, asked about in its own turn, was sent %d shutdowns, want the one", n)
	}
	if n := spawns.Load(); n != 1 {
		t.Errorf("%d backends spawned, want the installed one", n)
	}
}

// TestABackendThatNamesNoRunIsOfferedNoRestart: a restart stops a named run or nothing, so an
// older backend whose hello names no run is offered none: the dialog says this TUI cannot restart
// it, System › Restart backend… says why, and a Restart Now that reaches the host all the same
// sends it nothing.
func TestABackendThatNamesNoRunIsOfferedNoRestart(t *testing.T) {
	t.Parallel()
	sock := restartSock(t)
	nameless := otherDaemonAs(t, sock, rpc.Protocol-1, "")
	sess := NewSession(sock, func() (string, error) { return "", errors.New("nothing is to be spawned here") })
	r := runTUI(t, sess, Options{})
	r.s.WaitFor(t, "the mismatch, with no restart offered", func(sc string) bool {
		return strings.Contains(sc, "backend version mismatch") && strings.Contains(flat(sc), "cannot safely restart that backend") &&
			!strings.Contains(sc, "Restart Now")
	})
	r.h.p.Post(r.h.startRestart)
	r.waitKept(t, "restart: this backend does not say which run it is, so it cannot be stopped from here")
	r.h.p.Post(r.h.restartMismatch)
	if open := onLoop(r, func() bool { return r.h.mismatchOpen }); !open {
		t.Error("Restart Now on a backend that names no run closed the dialog")
	}
	if n := nameless.shutdowns.Load(); n != 0 {
		t.Errorf("a backend that names no run was sent %d shutdowns, want none", n)
	}
	select {
	case <-nameless.stopped:
		t.Error("a backend that names no run was stopped")
	default:
	}
}

// TestARegistrationsRestartThatMissedOffersTheNextBackend: the registrations dialog is about one
// backend, which is replaced by another that lacks the same registrations while the dialog is open.
// Restart Now stops nothing. No restart was made, so none is reported, and the backend there now is
// offered one in its own turn: that one stops it and starts this build.
func TestARegistrationsRestartThatMissedOffersTheNextBackend(t *testing.T) {
	t.Parallel()
	sock := restartSock(t)
	first := startDaemonWith(t, sock, kbNotes, daemonOpts{version: "v1"})
	var spawns atomic.Int32
	var second atomic.Pointer[daemon]
	sess := NewSession(sock, func() (string, error) {
		switch spawns.Add(1) {
		case 1:
			second.Store(startDaemonWith(t, sock, kbNotes, daemonOpts{version: "v2"}))
		case 2:
			startDaemonWith(t, sock, kbNotes, daemonOpts{version: "v-pro", reg: proTables})
		default:
			return "", errors.New("spawned already")
		}
		return "", nil
	})
	r := runTUI(t, sess, Options{Registrations: proTables})
	r.s.WaitFor(t, "the offer about the first backend", func(sc string) bool {
		return strings.Contains(sc, regQuestion) && strings.Contains(flat(sc), "This backend, autodoc v1, lacks")
	})
	first.stop()
	r.waitWithin(t, "the connection to the second backend", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.connected && r.h.session.Version() == "v2" })
	})
	r.h.p.Post(r.h.restartForRegistrations)
	r.waitKept(t, "restart: the backend is another by now, so nothing was stopped")
	r.waitWithin(t, "the offer about the second backend", daemonWait, func() bool {
		return strings.Contains(r.s.String(), regQuestion) && strings.Contains(flat(r.s.String()), "This backend, autodoc v2, lacks")
	})
	d := second.Load()
	select {
	case <-d.stopped:
		t.Fatal("the second backend was stopped by a restart asked of the first")
	default:
	}
	if onLoop(r, func() bool { return r.h.registrationRestart }) {
		t.Error("a restart that stopped nothing counts as one made")
	}
	onLoop(r, func() bool {
		r.h.awaitExit = func(ctx context.Context, _ int64) bool {
			select {
			case <-d.stopped:
				return true
			case <-ctx.Done():
				return false
			}
		}
		return true
	})
	r.h.p.Post(r.h.restartForRegistrations)
	r.waitWithin(t, "this build in the second backend's place", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.connected && r.h.session.Version() == "v-pro" })
	})
}

// TestTheRegistrationsDialogOffersNoRestartOfANamelessBackend: a backend that lacks what this
// build reads, and whose hello names no run: the dialog says what it lacks, with no Restart Now,
// and a Restart that reaches the host all the same begins none.
func TestTheRegistrationsDialogOffersNoRestartOfANamelessBackend(t *testing.T) {
	t.Parallel()
	sock := restartSock(t)
	refusingDaemonAs(t, sock, "")
	r := runTUI(t, NewSession(sock, func() (string, error) { return "", nil }), Options{Registrations: proTables})
	// read from the dialog's own state: the start's About box may be drawn over it
	r.waitWithin(t, "the dialog", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.registrationOffered })
	})
	if got := onLoop(r, func() string { can, _ := r.h.p.Tree().Source("App.canRestartRegistrations"); return can.Raw }); got != "false" {
		t.Errorf("the dialog's Restart Now is offered (%q) of a backend that names no run", got)
	}
	if onLoop(r, func() bool { r.h.restartForRegistrations(); return r.h.registrationRestart || r.h.restartAccepted }) {
		t.Error("a restart of a backend that names no run was begun")
	}
}
