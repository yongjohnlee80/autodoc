package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/config"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// THE DAEMON THAT SERVES NEXT IS STARTED BEFORE THE OLD ONE IS STOPPED (--serve --standby): what
// said it serves the protocol is the process that then serves, whatever is at the binary's path.

func standbyCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// binaryCopy is this test binary under a path of its own, which a cell may replace. Run with
// AUTODOC_TEST_MAIN=1 it is autodoc (TestMain).
func binaryCopy(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	from, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	path := filepath.Join(t.TempDir(), "autodoc-copy.exe")
	to, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(to, from); err != nil {
		t.Fatal(err)
	}
	if err := to.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// stoppedDaemon waits for an in-process daemon as a restart waits for a process.
func stoppedDaemon(d *daemon) func(context.Context, int64) bool {
	return func(ctx context.Context, _ int64) bool {
		select {
		case err := <-d.done:
			d.done <- err
			return true
		case <-ctx.Done():
			return false
		}
	}
}

func noSpawn(t *testing.T) func() (string, error) {
	return func() (string, error) { t.Error("a build was started from its path after the stop"); return "", nil }
}

// TestTheProcessThatSaidItServesIsTheOneThatServes: the binary's path is replaced by something
// that is no program at all once the old daemon has been stopped. The restart still ends with a
// daemon: the very process that stood by.
func TestTheProcessThatSaidItServesIsTheOneThatServes(t *testing.T) {
	t.Setenv("AUTODOC_TEST_MAIN", "1")
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	old := start(t, cfgPath, sock)
	ctx := standbyCtx(t)
	before, err := rpc.Probe(ctx, ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	bin := binaryCopy(t)
	e := loadEndpoints(t, cfgPath)
	var waiting int64
	r := restarter{
		spawn: noSpawn(t),
		standBy: func(ctx context.Context) (*client.Standby, error) {
			s, err := standByAs(ctx, bin, e, rpc.Protocol)
			if err == nil {
				waiting = s.PID()
				if now, perr := rpc.Probe(ctx, ipc.Network, sock); perr != nil || now.Instance != before.Instance {
					t.Errorf("with the next daemon standing by, the socket answers %+v (%v), want the old one still", now, perr)
				}
			}
			return s, err
		},
		waitGone: func(ctx context.Context, pid int64) bool {
			gone := stoppedDaemon(old)(ctx, pid)
			// moved aside, not overwritten: a running program's file cannot be on every system
			if err := os.Rename(bin, bin+".old"); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(bin, []byte("no program"), 0o700); err != nil {
				t.Error(err)
			}
			return gone
		},
		instance: before.Instance,
	}
	if _, _, err := r.restart(ctx, e); err != nil {
		t.Fatalf("the restart, with the path replaced after the stop: %v", err)
	}
	t.Cleanup(func() {
		runMain(t, nil, "--config", cfgPath, "--call", "sys.shutdown")
		client.WaitGone(context.Background(), waiting, 20*time.Second)
	})
	after, err := rpc.Probe(ctx, ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	if after.PID != waiting || after.Instance == before.Instance {
		t.Errorf("process %d serves (run %s), want the one that stood by, %d", after.PID, after.Instance, waiting)
	}
}

// TestANextDaemonThatIsNotReadyStopsNothing: a build that does not serve the protocol, one that
// does not know the mode, and a file that is no program: the old daemon stays the run it was, no
// handoff is left, and only the first is errNotServed.
func TestANextDaemonThatIsNotReadyStopsNothing(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	state := filepath.Join(dir, "state")
	cfgPath := configSharing(t, sock, state, filepath.Join(dir, "data"))
	start(t, cfgPath, sock)
	before, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	noProgram := filepath.Join(t.TempDir(), "autodoc.exe")
	if err := os.WriteFile(noProgram, []byte("no program"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, bin, main string
		serves          int64
		notServed       bool
	}{
		{"a build that does not serve the protocol", self, "1", rpc.Protocol + 1, true},
		{"a program that does not know the mode", self, "", rpc.Protocol, false}, // the test binary itself
		{"a file that is no program", noProgram, "1", rpc.Protocol, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("AUTODOC_TEST_MAIN", c.main)
			e := loadEndpoints(t, cfgPath)
			r := neverRestarts(t, before.Instance)
			r.standBy = func(ctx context.Context) (*client.Standby, error) { return standByAs(ctx, c.bin, e, c.serves) }
			_, _, err := r.restart(standbyCtx(t), e)
			if err == nil || errors.Is(err, errNotServed) != c.notServed || !strings.Contains(err.Error(), "nothing was stopped") {
				t.Errorf("the restart: %v; want it refused with nothing stopped, not served: %v", err, c.notServed)
			}
			after, perr := rpc.Probe(context.Background(), ipc.Network, sock)
			if perr != nil || after.Instance != before.Instance {
				t.Errorf("the old daemon afterwards: %+v (%v), want run %s still", after, perr, before.Instance)
			}
			if client.HasHandoff(state, sock) {
				t.Error("a restart that stopped nothing left its handoff")
			}
		})
	}
}

// TestARestartThatFailsLeavesNoDaemonStandingBy: the old daemon never goes. The restart fails, and
// the daemon that stood by for it has ended by the time it answers.
func TestARestartThatFailsLeavesNoDaemonStandingBy(t *testing.T) {
	t.Setenv("AUTODOC_TEST_MAIN", "1")
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	start(t, cfgPath, sock)
	ctx := standbyCtx(t)
	before, err := rpc.Probe(ctx, ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	e := loadEndpoints(t, cfgPath)
	var waiting int64
	r := restarter{
		spawn: noSpawn(t),
		standBy: func(ctx context.Context) (*client.Standby, error) {
			s, err := standByFor(ctx, e, rpc.Protocol)
			if err == nil {
				waiting = s.PID()
			}
			return s, err
		},
		waitGone: func(context.Context, int64) bool { return false },
		instance: before.Instance,
	}
	if _, _, err := r.restart(ctx, e); err == nil || !strings.Contains(err.Error(), "has not stopped") {
		t.Fatalf("a restart whose old daemon does not go: %v, want it to say so", err)
	}
	if waiting == 0 || !client.WaitGone(ctx, waiting, 0) {
		t.Errorf("the daemon that stood by (pid %d) runs on after the restart failed", waiting)
	}
}

// TestADaemonStandingByEndsWithItsStarter: the process that started it ends without a word, as one
// killed does: its pipes close. The daemon ends without serving: nothing ever answers on the socket.
func TestADaemonStandingByEndsWithItsStarter(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(standbyCtx(t), self, "--serve", "--config", cfgPath, "--standby", strconv.FormatInt(rpc.Protocol, 10))
	cmd.Env = append(os.Environ(), "AUTODOC_TEST_MAIN=1")
	var said bytes.Buffer
	cmd.Stderr = &said
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || line != client.StandbyReady+"\n" {
		t.Fatalf("standing by, it said %q (%v), want ready", line, err)
	}
	if _, err := rpc.Probe(context.Background(), ipc.Network, sock); err == nil {
		t.Error("a daemon standing by serves the socket already")
	}
	if _, err := os.Stat(filepath.Join(dir, "data")); err == nil {
		t.Error("a daemon standing by made the store's folder already")
	}
	_ = in.Close()
	err = cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(said.String(), "ends without serving") {
		t.Errorf("its starter gone, it ended with %v saying %q; want exit 1 and why", err, said.String())
	}
}

// TestStandByWaitsForTheWord: only the word serves. A protocol outside the build's range is refused
// before ready is said, another word and an end are no release, and a cancelled wait ends.
func TestStandByWaitsForTheWord(t *testing.T) {
	ctx := standbyCtx(t)
	for _, p := range []int64{rpc.Protocol + 1, rpc.MinProtocol - 1} {
		var out bytes.Buffer
		if err := standBy(ctx, p, strings.NewReader("serve\n"), &out); !errors.Is(err, errNotServed) || out.Len() != 0 {
			t.Errorf("protocol %d: %v, said %q; want errNotServed and nothing said", p, err, out.String())
		}
	}
	for in, want := range map[string]error{"serve\n": nil, "": errNotReleased, "stop\n": errNotReleased, "serve": errNotReleased} {
		var out bytes.Buffer
		if err := standBy(ctx, rpc.MinProtocol, strings.NewReader(in), &out); !errors.Is(err, want) || out.String() != "ready\n" {
			t.Errorf("told %q: %v, said %q; want %v after ready", in, err, out.String(), want)
		}
	}
	held, w := io.Pipe()
	defer w.Close()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := standBy(cancelled, rpc.Protocol, held, io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled wait: %v, want the cancellation", err)
	}
}

// badStandbyEnv makes this test binary a next daemon that never gets ready: "held" starts a child
// that keeps its stdout and ends itself, and "babbles" writes a line without an end.
const badStandbyEnv = "AUTODOC_TEST_BAD_STANDBY"

// heldFor is how long the child of "held" keeps the pipe: longer than its cell allows.
const heldFor = 25 * time.Second

func badStandby(how string) {
	switch how {
	case "held":
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), badStandbyEnv+"=child")
		cmd.Stdout = os.Stdout
		_ = cmd.Start()
	case "child":
		time.Sleep(heldFor)
	case "babbles":
		for {
			if _, err := os.Stdout.WriteString("not ready "); err != nil {
				break
			}
		}
	}
	os.Exit(1)
}

// TestAWaitForReadyEndsAtItsDeadline: the next daemon has ended, and a process it started keeps its
// stdout open, so the pipe never ends. The wait ends at its deadline all the same. One that writes
// and never ends its line is refused at once.
func TestAWaitForReadyEndsAtItsDeadline(t *testing.T) {
	dir := short(t)
	cfgPath := configSharing(t, ipc.ScratchAddr(dir, "s.sock"), filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	e := loadEndpoints(t, cfgPath)
	for how, deadline := range map[string]time.Duration{"held": 2 * time.Second, "babbles": 60 * time.Second} {
		t.Run(how, func(t *testing.T) {
			t.Setenv(badStandbyEnv, how)
			ctx, cancel := context.WithTimeout(context.Background(), deadline)
			defer cancel()
			began := time.Now()
			s, err := standByFor(ctx, e, rpc.Protocol)
			if err == nil {
				s.Abandon()
				t.Fatal("a daemon that never said ready is standing by")
			}
			if took := time.Since(began); took > heldFor/2 {
				t.Errorf("the wait took %s, want it ended by its deadline or by the line's bound", took)
			}
			if how == "held" && !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("the wait ended with %v, want its deadline", err)
			}
		})
	}
}

// TestTheDaemonThatAnswersMustServeWhatWasAsked: after the stop, the daemon that answers is not
// this build's: it speaks one protocol older and no other, as another client's may. Asked for that
// protocol, the restart prints it, whatever this build speaks itself. Asked for this build's, it
// fails, naming what answers, prints nothing, and does not say that nothing was stopped.
func TestTheDaemonThatAnswersMustServeWhatWasAsked(t *testing.T) {
	for name, serves := range map[string]int64{"it serves": rpc.Protocol - 1, "it does not": rpc.Protocol} {
		t.Run(name, func(t *testing.T) {
			dir := short(t)
			sock := ipc.ScratchAddr(dir, "s.sock")
			cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
			old := start(t, cfgPath, sock)
			ctx := standbyCtx(t)
			before, err := rpc.Probe(ctx, ipc.Network, sock)
			if err != nil {
				t.Fatal(err)
			}
			r := restarter{
				spawn: noSpawn(t),
				waitGone: func(ctx context.Context, pid int64) bool {
					gone := stoppedDaemon(old)(ctx, pid)
					olderDaemon(t, sock, filepath.Join(dir, "data", config.StoreName), rpc.Protocol-1)
					return gone
				},
				serves:   serves,
				instance: before.Instance,
			}
			var out bytes.Buffer
			err = r.restartServing(ctx, loadEndpoints(t, cfgPath), &out)
			if serves == rpc.Protocol-1 {
				if err != nil || !strings.Contains(out.String(), olderRun) {
					t.Errorf("a daemon that serves protocol %d: %q, %v; want it printed", serves, out.String(), err)
				}
				return
			}
			if err == nil || errors.Is(err, errNotServed) || !strings.Contains(err.Error(), "the old backend was stopped") || out.Len() != 0 {
				t.Errorf("a daemon that does not serve protocol %d: %q, %v; want nothing printed and what happened", serves, out.String(), err)
			}
		})
	}
}
