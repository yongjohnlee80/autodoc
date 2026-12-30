package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/server/rpc/msgpackrpc"

	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// A STOP NAMES ITS RUN. A daemon is stopped by the run its hello names, on the connection that
// said that hello: one that took its place on the same socket is sent nothing.

// runDaemon is a daemon of one protocol that says which run it is. shutdowns counts every
// sys.shutdown it received, admitted or not: what a test asserts a daemon was never asked.
type runDaemon struct {
	stopped   chan struct{}
	shutdowns atomic.Int32
	hellos    atomic.Int32
	// opened and closed count the connections it accepted and the ones that have ended since: a
	// connection a client gave up and did not close stays open here
	opened, closed atomic.Int32
	cancel         context.CancelFunc
}

// countedListener counts the connections it accepts, and each one's end, for its daemon.
type countedListener struct {
	net.Listener
	d *runDaemon
}

func (l countedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.d.opened.Add(1)
	return &countedConn{Conn: c, d: l.d}, nil
}

type countedConn struct {
	net.Conn
	d    *runDaemon
	once sync.Once
}

func (c *countedConn) Close() error {
	c.once.Do(func() { c.d.closed.Add(1) })
	return c.Conn.Close()
}

// open is how many of the connections it accepted have not ended.
func (d *runDaemon) open() int32 { return d.opened.Load() - d.closed.Load() }

// startRun serves sock as a daemon of protocol proto that is the run instance: a probe is answered
// whatever it declares, a hello is admitted at proto alone, and sys.shutdown, admitted, stops it.
func startRun(t *testing.T, sock string, proto int64, instance string) *runDaemon {
	t.Helper()
	return startRunSaying(t, sock, proto, proto, instance, nil)
}

// startRunSaying is startRun for a daemon that serves from protocol low to proto, admitting a hello
// anywhere in that range, and whose hello says more beside (its store, say).
func startRunSaying(t *testing.T, sock string, low, proto int64, instance string, more map[string]any) *runDaemon {
	t.Helper()
	ln, err := listenAgain(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &runDaemon{stopped: make(chan struct{}), cancel: cancel}
	srv := golibrpc.New(msgpackrpc.New(nil), golibrpc.WithListener(countedListener{Listener: ln, d: d}))
	srv.Handle("sys.hello", func(_ context.Context, req *golibrpc.Request) (any, error) {
		reply := map[string]any{"protocol": proto, "min_protocol": low, "version": fmt.Sprintf("v-p%d", proto), "pid": int64(os.Getpid())}
		if instance != "" {
			reply["instance"] = instance
		}
		for k, v := range more {
			reply[k] = v
		}
		m, _ := req.Params[0].(map[string]any)
		declared, said := m["protocol"].(int64)
		if !said {
			return reply, nil
		}
		d.hellos.Add(1)
		if declared < low || declared > proto {
			return nil, &golibrpc.Error{Code: rpc.CodeProtocolMismatch, Message: fmt.Sprintf("protocol mismatch: client %d, server %d", declared, proto)}
		}
		req.Session.SetValue("hello", true)
		reply["server_protocol"], reply["protocol"] = proto, declared // the session's, and the daemon's own
		return reply, nil
	})
	srv.Handle("sys.shutdown", func(_ context.Context, req *golibrpc.Request) (any, error) {
		d.shutdowns.Add(1)
		if ok, _ := req.Session.Value("hello").(bool); !ok {
			return nil, &golibrpc.Error{Code: rpc.CodeHandshakeRequired, Message: "handshake required"}
		}
		go cancel()
		return nil, nil
	})
	go func() { _ = srv.Run(ctx); close(d.stopped) }()
	t.Cleanup(d.end)
	return d
}

// end stops the daemon as a kill would, with no shutdown asked of it.
func (d *runDaemon) end() { d.cancel(); <-d.stopped }

// runs reports whether the daemon is still serving.
func (d *runDaemon) runs() bool {
	select {
	case <-d.stopped:
		return false
	default:
		return true
	}
}

func dialRun(t *testing.T, sock string) *golibrpc.Client {
	t.Helper()
	cli, err := golibrpc.Dial(context.Background(), sock, msgpackrpc.New(nil), golibrpc.ClientNetwork(ipc.Network), golibrpc.WithConnDialer(ipc.RPCDialer))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func within(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// TestStopInstanceStopsTheRunItNamesAndNoOther: the shutdown follows the hello only when that
// hello names the run asked about. Another run's name, and no name, send the daemon no shutdown and
// leave it serving; its own name stops it.
func TestStopInstanceStopsTheRunItNamesAndNoOther(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	d := startRun(t, sock, rpc.Protocol, "run-a")
	ctx := within(t)
	for _, other := range []string{"run-b", ""} {
		err := StopInstance(ctx, dialRun(t, sock), rpc.Protocol, rpc.CLIName, other)
		if !errors.Is(err, ErrInstanceChanged) {
			t.Errorf("stopping run %q of a daemon that is run-a: %v, want ErrInstanceChanged", other, err)
		}
	}
	if n := d.shutdowns.Load(); n != 0 || !d.runs() {
		t.Fatalf("the daemon was sent %d shutdowns for runs it is not (serving: %v), want none", n, d.runs())
	}
	if err := StopInstance(ctx, dialRun(t, sock), rpc.Protocol, rpc.CLIName, "run-a"); err != nil {
		t.Fatalf("stopping the run by its own name: %v", err)
	}
	select {
	case <-d.stopped:
	case <-ctx.Done():
		t.Fatal("the daemon named by its own run did not stop")
	}
	if n := d.shutdowns.Load(); n != 1 {
		t.Errorf("the daemon was sent %d shutdowns, want the one", n)
	}
}

// TestAnEmptyInstanceSendsNoHello: with no run named there is nothing a hello could confirm, so
// the daemon is not spoken to at all.
func TestAnEmptyInstanceSendsNoHello(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	d := startRun(t, sock, rpc.Protocol, "run-a")
	if err := StopInstance(within(t), dialRun(t, sock), rpc.Protocol, rpc.CLIName, ""); !errors.Is(err, ErrInstanceChanged) {
		t.Fatalf("stopping no run: %v, want ErrInstanceChanged", err)
	}
	if h, s := d.hellos.Load(), d.shutdowns.Load(); h != 0 || s != 0 {
		t.Errorf("the daemon heard %d hellos and %d shutdowns, want neither", h, s)
	}
}

// TestStopInstanceTakesARefusedHelloForAnotherDaemon: the run that was named admitted the protocol
// it is stopped at. A daemon that refuses that protocol is another one: nothing is asked of it, and
// the answer is the one a changed run gets, so the caller looks again instead of reporting a fault.
func TestStopInstanceTakesARefusedHelloForAnotherDaemon(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	d := startRun(t, sock, rpc.Protocol, "run-b")
	err := StopInstance(within(t), dialRun(t, sock), rpc.Protocol-1, rpc.CLIName, "run-a")
	if !errors.Is(err, ErrInstanceChanged) {
		t.Fatalf("stopping a run at a protocol the daemon there refuses: %v, want ErrInstanceChanged", err)
	}
	if n := d.shutdowns.Load(); n != 0 || !d.runs() {
		t.Errorf("the daemon was sent %d shutdowns (serving: %v), want none", n, d.runs())
	}
}

// TestStopStaleStopsNothingOnceTheOlderDaemonIsAnother: an older daemon refuses this build, and
// the session keeps its run with what it said (Stale). Replaced on the same socket by another
// older daemon before the stop's dial, the replacement is sent no shutdown; the run kept is the
// one a later stop still names.
func TestStopStaleStopsNothingOnceTheOlderDaemonIsAnother(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	a := startRun(t, sock, rpc.Protocol-1, "run-a")
	sess := NewSession(sock, nil)
	t.Cleanup(sess.Close)
	ctx := within(t)
	var mismatch *MismatchError
	if err := sess.Connect(ctx); !errors.As(err, &mismatch) {
		t.Fatalf("connecting to an older daemon: %v, want a mismatch", err)
	}
	old := sess.Stale()
	if old == nil || old.Instance != "run-a" || old.Protocol != rpc.Protocol-1 {
		t.Fatalf("the older daemon kept: %+v, want run-a at protocol %d", old, rpc.Protocol-1)
	}
	a.end()
	b := startRun(t, sock, rpc.Protocol-1, "run-b")
	if err := sess.StopStale(ctx, "run-a"); !errors.Is(err, ErrInstanceChanged) {
		t.Fatalf("stopping run-a with run-b on its socket: %v, want ErrInstanceChanged", err)
	}
	if n := b.shutdowns.Load(); n != 0 || !b.runs() {
		t.Fatalf("the replacement was sent %d shutdowns (serving: %v), want none", n, b.runs())
	}
	if n := a.shutdowns.Load(); n != 0 {
		t.Errorf("run-a, ended before the stop, counted %d shutdowns", n)
	}
}

// TestStopStaleStopsTheOlderDaemonItNames: the same stop, with the older daemon still the run it
// was, stops it, over a hello at its own protocol.
func TestStopStaleStopsTheOlderDaemonItNames(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	a := startRun(t, sock, rpc.Protocol-1, "run-a")
	sess := NewSession(sock, nil)
	t.Cleanup(sess.Close)
	ctx := within(t)
	var mismatch *MismatchError
	if err := sess.Connect(ctx); !errors.As(err, &mismatch) {
		t.Fatalf("connecting to an older daemon: %v, want a mismatch", err)
	}
	if err := sess.StopStale(ctx, "run-a"); err != nil {
		t.Fatalf("stopping the older daemon by its run: %v", err)
	}
	select {
	case <-a.stopped:
	case <-ctx.Done():
		t.Fatal("the older daemon did not stop")
	}
}

// TestAnOlderDaemonThatSaysNoRunIsKeptWithNone: a daemon whose hello names no instance is kept as
// stale with an empty one, which no stop can name.
func TestAnOlderDaemonThatSaysNoRunIsKeptWithNone(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	a := startRun(t, sock, rpc.Protocol-1, "")
	sess := NewSession(sock, nil)
	t.Cleanup(sess.Close)
	ctx := within(t)
	var mismatch *MismatchError
	if err := sess.Connect(ctx); !errors.As(err, &mismatch) {
		t.Fatalf("connecting to an older daemon: %v, want a mismatch", err)
	}
	if old := sess.Stale(); old == nil || old.Instance != "" {
		t.Fatalf("the older daemon kept: %+v, want one with no instance", old)
	}
	if err := sess.StopStale(ctx, ""); !errors.Is(err, ErrInstanceChanged) {
		t.Fatalf("stopping a daemon that names no run: %v, want ErrInstanceChanged", err)
	}
	if n := a.shutdowns.Load(); n != 0 || !a.runs() {
		t.Errorf("a daemon that names no run was sent %d shutdowns (serving: %v), want none", n, a.runs())
	}
}

// TestShutdownStopsTheConnectedRunOrNothing: the connected daemon is stopped only while the
// session is at the generation, and its daemon the run, that were named. Another run's name, a
// generation that has moved, and no name each send nothing. After a reconnect to another daemon,
// the first daemon's generation and run, which a question still open would hold, stop nothing: the
// replacement is asked nothing until it is named itself.
func TestShutdownStopsTheConnectedRunOrNothing(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	a := startRun(t, sock, rpc.Protocol, "run-a")
	sess := NewSession(sock, nil)
	t.Cleanup(sess.Close)
	ctx := within(t)
	if err := sess.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	gen := sess.Gen()
	if got := sess.Instance(); got != "run-a" {
		t.Fatalf("the session's instance = %q, want run-a", got)
	}
	for name, try := range map[string]func() error{
		"another run's name":       func() error { return sess.Shutdown(ctx, gen, "run-b") },
		"a generation not reached": func() error { return sess.Shutdown(ctx, gen+1, "run-a") },
		"an earlier generation":    func() error { return sess.Shutdown(ctx, gen-1, "run-a") },
		"no name":                  func() error { return sess.Shutdown(ctx, gen, "") },
	} {
		if err := try(); !errors.Is(err, ErrInstanceChanged) {
			t.Errorf("%s: %v, want ErrInstanceChanged", name, err)
		}
	}
	if n := a.shutdowns.Load(); n != 0 || !a.runs() {
		t.Fatalf("the daemon was sent %d shutdowns (serving: %v), want none", n, a.runs())
	}

	// the daemon is replaced, and the session connects to the replacement: the question asked
	// about run-a still holds run-a's generation
	a.end()
	b := startRun(t, sock, rpc.Protocol, "run-b")
	if err := sess.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sess.Shutdown(ctx, gen, "run-a"); !errors.Is(err, ErrInstanceChanged) {
		t.Fatalf("stopping run-a after a reconnect to run-b: %v, want ErrInstanceChanged", err)
	}
	if err := sess.Shutdown(ctx, sess.Gen(), "run-a"); !errors.Is(err, ErrInstanceChanged) {
		t.Fatalf("stopping run-a at run-b's generation: %v, want ErrInstanceChanged", err)
	}
	if n := b.shutdowns.Load(); n != 0 || !b.runs() {
		t.Fatalf("the replacement was sent %d shutdowns (serving: %v), want none", n, b.runs())
	}
	if err := sess.Shutdown(ctx, sess.Gen(), "run-b"); err != nil {
		t.Fatalf("stopping the connected run by its own generation and name: %v", err)
	}
	select {
	case <-b.stopped:
	case <-ctx.Done():
		t.Fatal("the connected daemon did not stop")
	}
	if n := b.shutdowns.Load(); n != 1 {
		t.Errorf("the connected daemon was sent %d shutdowns, want the one", n)
	}
}

// TestASessionWithNoConnectionNamesNoRun: Instance is the connected daemon's; with none, or once
// the session is closed, it is empty, and a stop that names the last run reaches nothing.
func TestASessionWithNoConnectionNamesNoRun(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	a := startRun(t, sock, rpc.Protocol, "run-a")
	sess := NewSession(sock, nil)
	if got := sess.Instance(); got != "" {
		t.Errorf("before any connection the instance = %q, want none", got)
	}
	ctx := within(t)
	if err := sess.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	gen := sess.Gen()
	sess.Close()
	if got := sess.Instance(); got != "" {
		t.Errorf("after Close the instance = %q, want none", got)
	}
	if err := sess.Shutdown(ctx, gen, "run-a"); !errors.Is(err, ErrInstanceChanged) {
		t.Errorf("a stop on a closed session: %v, want ErrInstanceChanged", err)
	}
	if n := a.shutdowns.Load(); n != 0 || !a.runs() {
		t.Errorf("the daemon was sent %d shutdowns (serving: %v), want none", n, a.runs())
	}
}

// listenAgain is ipc.Listen for a cell that binds the address of a daemon it has just ended. A
// process another cell is starting holds copies of this one's sockets until it runs its program,
// so an ended daemon's address can still be a live listener's for a moment.
func listenAgain(sock string) (net.Listener, error) {
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		ln, err := ipc.Listen(sock, func(error) {})
		if err == nil {
			return ln, nil
		}
		if !errors.Is(err, ipc.ErrInUse) || time.Now().After(deadline) {
			return nil, err
		}
	}
}
