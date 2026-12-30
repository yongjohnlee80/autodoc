package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/server/rpc/msgpackrpc"

	"github.com/yongjohnlee80/autodoc/core/config"
	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/endpoint"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// olderRun is the run olderDaemon says it is, as every AutoDoc's hello names its own.
const olderRun = "older-run"

// olderDaemon serves sock as an AutoDoc of protocol proto would for a restart, serving the store
// at storePath (made here, as that daemon would have): a probe hello is answered whatever it
// declares, with the store's id and its run (olderRun), a declared one only at proto, and
// sys.shutdown only after it. declared reports the protocol a hello declared; stopped closes once
// it has shut down.
func olderDaemon(t *testing.T, sock, storePath string, proto int64) (stopped chan struct{}, declared *atomic.Int64) {
	t.Helper()
	stopped, declared, _ = olderDaemonSaying(t, sock, storePath, proto, olderRun)
	return stopped, declared
}

// olderDaemonSaying is olderDaemon as the run instance ("" for a daemon that names none).
// shutdowns counts every sys.shutdown it received.
func olderDaemonSaying(t *testing.T, sock, storePath string, proto int64, instance string) (stopped chan struct{}, declared *atomic.Int64, shutdowns *atomic.Int32) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(storePath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(context.Background(), storePath)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	storeID, err := store.Identity(storePath)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(sock, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	declared = &atomic.Int64{}
	ctx, cancel := context.WithCancel(context.Background())
	srv := golibrpc.New(msgpackrpc.New(nil), golibrpc.WithListener(ln))
	srv.Handle("sys.hello", func(_ context.Context, req *golibrpc.Request) (any, error) {
		reply := map[string]any{"server": rpc.ServerName, "protocol": proto, "min_protocol": proto,
			"version": fmt.Sprintf("v-p%d", proto), "pid": int64(4242), "store_id": storeID}
		if instance != "" {
			reply["instance"] = instance
		}
		m, _ := req.Params[0].(map[string]any)
		p, ok := m["protocol"]
		if !ok {
			return reply, nil
		}
		declared.Store(p.(int64))
		if p != proto {
			return nil, &golibrpc.Error{Code: rpc.CodeProtocolMismatch, Message: fmt.Sprintf("protocol mismatch: client %v, server %d", p, proto)}
		}
		req.Session.SetValue("hello", true)
		return reply, nil
	})
	shutdowns = &atomic.Int32{}
	srv.Handle("sys.shutdown", func(_ context.Context, req *golibrpc.Request) (any, error) {
		shutdowns.Add(1)
		if ok, _ := req.Session.Value("hello").(bool); !ok {
			return nil, &golibrpc.Error{Code: rpc.CodeHandshakeRequired, Message: "handshake required"}
		}
		go cancel()
		return nil, nil
	})
	stopped = make(chan struct{})
	go func() { _ = srv.Run(ctx); close(stopped) }()
	t.Cleanup(func() { cancel(); <-stopped })
	return stopped, declared, shutdowns
}

func loadEndpoints(t *testing.T, path string) *endpoint.Endpoints {
	t.Helper()
	e, err := endpoint.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// spawnCounting is a restart's spawn that starts this build's daemon in-process, counting spawns.
func spawnCounting(t *testing.T, cfgPath, sock string, n *atomic.Int32, started **daemon) func() (string, error) {
	return func() (string, error) {
		n.Add(1)
		*started = start(t, cfgPath, sock)
		return "", nil
	}
}

func restartOnce(t *testing.T, r restarter, cfgPath string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out bytes.Buffer
	err := r.run(ctx, loadEndpoints(t, cfgPath), &out)
	return out.String(), err
}

// TestRestartReplacesAnOlderDaemon: a daemon of an older protocol, which this build's hello would be
// refused by, is stopped over a hello at ITS protocol, waited on by its pid, and this build starts in
// its place on the same socket: once, and only after the old one is gone.
func TestRestartReplacesAnOlderDaemon(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	stopped, declared := olderDaemon(t, sock, filepath.Join(dir, "data", config.StoreName), rpc.Protocol-1)
	var spawns atomic.Int32
	var fresh *daemon
	var waitedOn int64
	r := restarter{
		spawn: spawnCounting(t, cfgPath, sock, &spawns, &fresh),
		waitGone: func(ctx context.Context, pid int64) bool {
			waitedOn = pid
			select {
			case <-stopped:
				return true
			case <-ctx.Done():
				return false
			}
		},
	}
	got, err := restartOnce(t, r, cfgPath)
	if err != nil {
		t.Fatalf("--restart: %v", err)
	}
	if got != "unix\t"+sock+"\n" {
		t.Errorf("--restart printed %q, want the socket", got)
	}
	if d := declared.Load(); d != rpc.Protocol-1 {
		t.Errorf("the older daemon's hello declared protocol %d, want its own %d", d, rpc.Protocol-1)
	}
	if waitedOn != 4242 {
		t.Errorf("waited on pid %d, want the older daemon's 4242", waitedOn)
	}
	if n := spawns.Load(); n != 1 {
		t.Fatalf("%d daemons spawned, want one", n)
	}
	info, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil || info.Protocol != rpc.Protocol {
		t.Errorf("after the restart the socket answers %+v (%v), want this build's protocol %d", info, err, rpc.Protocol)
	}
}

// TestRestartReplacesACurrentDaemon: a forced restart of a daemon of this build's own protocol stops
// it and starts another: a new instance answers where the old one did.
func TestRestartReplacesACurrentDaemon(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	old := start(t, cfgPath, sock)
	before, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	var spawns atomic.Int32
	var fresh *daemon
	r := restarter{
		spawn: spawnCounting(t, cfgPath, sock, &spawns, &fresh),
		waitGone: func(ctx context.Context, _ int64) bool {
			select {
			case err := <-old.done: // runServe returned: the store lease is released
				old.done <- err
				return true
			case <-ctx.Done():
				return false
			}
		},
	}
	if _, err := restartOnce(t, r, cfgPath); err != nil {
		t.Fatalf("--restart: %v", err)
	}
	after, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil {
		t.Fatalf("nothing answers after the restart: %v", err)
	}
	if after.Instance == before.Instance || spawns.Load() != 1 {
		t.Errorf("instance %s → %s with %d spawns: want a new daemon, spawned once", before.Instance, after.Instance, spawns.Load())
	}
}

// TestRestartWithNothingServingStarts: with no daemon, a restart is a start.
func TestRestartWithNothingServingStarts(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	var spawns atomic.Int32
	var fresh *daemon
	r := restarter{
		spawn:    spawnCounting(t, cfgPath, sock, &spawns, &fresh),
		waitGone: func(context.Context, int64) bool { t.Error("waited on a daemon that was not there"); return true },
	}
	got, err := restartOnce(t, r, cfgPath)
	if err != nil || got != "unix\t"+sock+"\n" || spawns.Load() != 1 {
		t.Errorf("--restart with nothing serving: %q, %v, %d spawns; want the socket, started once", got, err, spawns.Load())
	}
}

// TestRestartLeavesAnotherStoresDaemonAlone: a daemon answering on the socket for another store is
// neither stopped nor replaced: the restart refuses with the store mismatch, as --ensure does.
func TestRestartLeavesAnotherStoresDaemonAlone(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	start(t, configSharing(t, sock, filepath.Join(dir, "state-a"), filepath.Join(dir, "data-a")), sock)
	before, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	cfgB := configSharing(t, sock, filepath.Join(dir, "state-b"), filepath.Join(dir, "data-b"))
	r := restarter{
		spawn:    func() (string, error) { t.Error("spawned over another store's daemon"); return "", nil },
		waitGone: func(context.Context, int64) bool { t.Error("waited on another store's daemon"); return true },
	}
	_, err = restartOnce(t, r, cfgB)
	var mm *client.StoreMismatchError
	if !errors.As(err, &mm) {
		t.Errorf("--restart over another store's daemon: %v, want a store mismatch", err)
	}
	after, perr := rpc.Probe(context.Background(), ipc.Network, sock)
	if perr != nil || after.Instance != before.Instance {
		t.Errorf("another store's daemon was disturbed: %+v (%v)", after, perr)
	}
}

// TestRestartStartsNothingWhileTheOldDaemonLives: when the stopped daemon's process has not gone in
// time, the restart fails saying so, and starts nothing into a store lease still held.
func TestRestartStartsNothingWhileTheOldDaemonLives(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	olderDaemon(t, sock, filepath.Join(dir, "data", config.StoreName), rpc.Protocol-1)
	r := restarter{
		spawn:    func() (string, error) { t.Error("spawned while the old daemon lives"); return "", nil },
		waitGone: func(context.Context, int64) bool { return false },
	}
	_, err := restartOnce(t, r, cfgPath)
	if err == nil || !strings.Contains(err.Error(), "has not stopped") {
		t.Errorf("--restart with a daemon that does not exit: %v, want it to say so", err)
	}
}

// A RESTART NAMES ITS RUN (--print-daemon --restart --instance): another program restarts the
// daemon its user was asked about, and no other.

// neverRestarts is a restarter that must stop and start nothing: the instance it names is not the
// daemon's.
func neverRestarts(t *testing.T, instance string) restarter {
	return restarter{
		spawn: func() (string, error) { t.Error("spawned, with another run holding the store"); return "", nil },
		waitGone: func(context.Context, int64) bool {
			t.Error("waited on a daemon that was not asked to stop")
			return true
		},
		instance: instance,
	}
}

// TestRestartByInstanceLeavesAnotherRunAlone: asked to restart a run that is not the one holding
// the store, the restart stops nothing, starts nothing, and leaves no handoff: the daemon there is
// the same run afterwards, and the answer is the one a changed run gets.
func TestRestartByInstanceLeavesAnotherRunAlone(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	state := filepath.Join(dir, "state")
	cfgPath := configSharing(t, sock, state, filepath.Join(dir, "data"))
	start(t, cfgPath, sock)
	before, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	out, err := restartOnce(t, neverRestarts(t, "a-run-that-is-gone"), cfgPath)
	if !errors.Is(err, client.ErrInstanceChanged) || out != "" {
		t.Fatalf("restarting another run than the holder: %q, %v; want nothing printed and ErrInstanceChanged", out, err)
	}
	after, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil || after.Instance != before.Instance {
		t.Errorf("the holder after a restart that named another run: %+v (%v), want run %s still", after, err, before.Instance)
	}
	if client.HasHandoff(state, sock) {
		t.Error("a restart that stopped nothing left its handoff")
	}
}

// TestRestartByInstanceReplacesTheRunItNames: named by its own run, the daemon is stopped and
// this build starts in its place, once.
func TestRestartByInstanceReplacesTheRunItNames(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	old := start(t, cfgPath, sock)
	before, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	var spawns atomic.Int32
	var fresh *daemon
	r := restarter{
		spawn: spawnCounting(t, cfgPath, sock, &spawns, &fresh),
		waitGone: func(ctx context.Context, _ int64) bool {
			select {
			case err := <-old.done:
				old.done <- err
				return true
			case <-ctx.Done():
				return false
			}
		},
		instance: before.Instance,
	}
	if _, err := restartOnce(t, r, cfgPath); err != nil {
		t.Fatalf("restarting the holder by its run: %v", err)
	}
	after, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil || after.Instance == before.Instance || spawns.Load() != 1 {
		t.Errorf("after the restart: %+v (%v), %d spawns; want a new run, spawned once", after, err, spawns.Load())
	}
}

// TestARestartWhoseProbeFailedIsNotTheRunItWasToStop: the restart's first probe fails though the run
// named serves, and the connect after it finds that run. It was sent no shutdown, so the restart is an
// error that says so, and names no daemon as the one that serves next.
func TestARestartWhoseProbeFailedIsNotTheRunItWasToStop(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	start(t, cfgPath, sock)
	before, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	e, err := endpoint.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	r := restarter{
		spawn:    func() (string, error) { t.Error("started a daemon beside the one that serves"); return "", nil },
		waitGone: func(context.Context, int64) bool { t.Error("waited on a daemon that was not stopped"); return true },
		probe: func(context.Context, string, endpoint.Paths) (rpc.ProbeInfo, error) {
			return rpc.ProbeInfo{}, errors.New("no answer in time")
		},
		serves:   rpc.Protocol,
		instance: before.Instance,
	}
	var out bytes.Buffer
	if err := r.restartServing(context.Background(), e, &out); !errors.Is(err, errStillServes) || out.Len() != 0 {
		t.Errorf("a restart that stopped nothing: %v, printing %q; want errStillServes and nothing printed", err, out.String())
	}
	after, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil || after.Instance != before.Instance {
		t.Errorf("the run named after it: %+v (%v), want it serving still", after, err)
	}
}

// TestARestartByInstanceWithNothingServingStarts: the run named is gone and nothing took its
// place: there is nothing to stop, and the restart is a start.
func TestARestartByInstanceWithNothingServingStarts(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	var spawns atomic.Int32
	var fresh *daemon
	r := restarter{
		spawn:    spawnCounting(t, cfgPath, sock, &spawns, &fresh),
		waitGone: func(context.Context, int64) bool { t.Error("waited on a daemon that was not there"); return true },
		instance: "a-run-that-is-gone",
	}
	got, err := restartOnce(t, r, cfgPath)
	if err != nil || got != "unix\t"+sock+"\n" || spawns.Load() != 1 {
		t.Errorf("a restart by instance with nothing serving: %q, %v, %d spawns; want the socket, started once", got, err, spawns.Load())
	}
}

// TestTheStopReachesOnlyTheRunItNames: the stop itself is tied to the run, on its own connection:
// a daemon that took the place of the one probed, between the probe and the stop's dial, is sent
// no shutdown, whether it speaks the protocol the stop declares or refuses it.
func TestTheStopReachesOnlyTheRunItNames(t *testing.T) {
	for name, proto := range map[string]int64{"of the same protocol": rpc.Protocol - 1, "of another protocol": rpc.Protocol - 2} {
		t.Run(name, func(t *testing.T) {
			dir := short(t)
			sock := ipc.ScratchAddr(dir, "s.sock")
			stopped, _, shutdowns := olderDaemonSaying(t, sock, filepath.Join(dir, "data", config.StoreName), proto, "the-replacement")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			// what the probe saw: the run "the-one-probed", at protocol rpc.Protocol-1
			err := stopDaemon(ctx, sock, rpc.Protocol-1, "the-one-probed")
			if !errors.Is(err, client.ErrInstanceChanged) {
				t.Fatalf("stopping a run that was replaced: %v, want ErrInstanceChanged", err)
			}
			select {
			case <-stopped:
				t.Fatal("the replacement stopped")
			default:
			}
			if n := shutdowns.Load(); n != 0 {
				t.Errorf("the replacement was sent %d shutdowns, want none", n)
			}
		})
	}
}

// TestARestartRefusesADaemonThatNamesNoRun: --print-endpoint --restart names the run its own probe
// found. A daemon whose hello names none cannot be named, so it is not stopped and nothing starts
// over it.
func TestARestartRefusesADaemonThatNamesNoRun(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	_, _, shutdowns := olderDaemonSaying(t, sock, filepath.Join(dir, "data", config.StoreName), rpc.Protocol-1, "")
	_, err := restartOnce(t, neverRestarts(t, ""), cfgPath)
	if err == nil || !strings.Contains(err.Error(), "does not say which run it is") {
		t.Fatalf("restarting a daemon that names no run: %v, want it to say so", err)
	}
	if n := shutdowns.Load(); n != 0 {
		t.Errorf("a daemon that names no run was sent %d shutdowns, want none", n)
	}
}

// TestARestartIntoABuildThatDoesNotServeStopsNothing: --serves is checked by the run that would
// stop the daemon, in the build that would start. Outside this build's range, on either side, the
// daemon is left as it is and nothing is printed.
func TestARestartIntoABuildThatDoesNotServeStopsNothing(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfgPath := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	start(t, cfgPath, sock)
	before, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	for _, serves := range []int64{rpc.Protocol + 1, rpc.MinProtocol - 1} {
		var out bytes.Buffer
		err := runRestartDaemon(context.Background(), cfgPath, before.Instance, serves, &out)
		if !errors.Is(err, errNotServed) || out.Len() != 0 {
			t.Errorf("--serves %d: %q, %v; want nothing printed and errNotServed", serves, out.String(), err)
		}
	}
	after, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil || after.Instance != before.Instance {
		t.Errorf("the daemon after two restarts this build cannot serve: %+v (%v), want run %s still", after, err, before.Instance)
	}
}
