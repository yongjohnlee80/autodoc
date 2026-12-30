package app

import (
	"context"
	"errors"
	"fmt"
	"io"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/server/rpc/msgpackrpc"

	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/endpoint"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// restartClientName is the name a restart's hello gives: not the TUI's, which a daemon admits only
// at its own protocol, while this one declares whatever protocol the daemon speaks.
const restartClientName = "autodoc-restart"

// restartExitWait bounds waiting for the stopped daemon's process to go before this build starts.
const restartExitWait = client.RestartWait

// restarter is a restart's moving parts; the tests replace the spawn and the wait.
type restarter struct {
	spawn    func() (string, error)
	waitGone func(ctx context.Context, pid int64) bool
	// instance, when not "", is the one run this restart stops: a holder that is another run is
	// left as it is (client.ErrInstanceChanged). "" stops the run the restart's own probe found.
	instance string
}

// errNotServed is a restart refused before anything was stopped: this build, the one that would
// start, does not serve the protocol the caller needs.
var errNotServed = errors.New("restart: this build does not serve that protocol")

// runRestart is --print-endpoint --restart: the daemon serving this config's store stops, and this
// build starts in its place, then prints its endpoint as --print-endpoint does. AutoVim's
// maintenance and its protocol-mismatch offer run it, so the plugin never stops or spawns a daemon
// itself. Whatever protocol the running daemon speaks, it is stopped over a connection that
// declares that protocol, with sys.hello and sys.shutdown alone (frozen across protocols), as the
// TUI's restart stops an older backend. A handoff holds the other clients back from spawning
// meanwhile, so the build that serves next is this one. With nothing serving, it only starts. The
// daemon stopped is the run this restart's own probe found (restarter.restart).
func runRestart(ctx context.Context, configPath string, out io.Writer) error {
	e, err := endpoint.Load(configPath)
	if err != nil {
		return err
	}
	r := restarter{
		spawn:    func() (string, error) { return spawnFor(e) },
		waitGone: func(ctx context.Context, pid int64) bool { return client.WaitGone(ctx, pid, restartExitWait) },
	}
	return r.run(ctx, e, out)
}

func (r restarter) run(ctx context.Context, e *endpoint.Endpoints, out io.Writer) error {
	addr, _, err := r.restart(ctx, e)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "unix\t%s\n", addr)
	return err
}

// restart stops the daemon serving e's store and starts this build in its place; it answers where
// the new one answers, and the store's paths. The daemon is stopped by its run: the one r.instance
// names, else the one the probe here found, and the hello on the connection that carries the
// shutdown must name that run (client.StopInstance), so a daemon that took its place meanwhile is
// sent nothing. With r.instance set and another run holding the store, nothing is stopped and
// nothing started: client.ErrInstanceChanged.
func (r restarter) restart(ctx context.Context, e *endpoint.Endpoints) (string, endpoint.Paths, error) {
	// the handoff below is written in the state directory
	if err := e.MakeStateDir(); err != nil {
		return "", endpoint.Paths{}, err
	}
	p, err := e.Paths()
	if err != nil {
		return "", endpoint.Paths{}, err
	}
	session := client.NewSession(p.Socket, r.spawn).UseHandoffs(p.StateDir).ForPaths(p)
	defer session.Close()

	addr := endpoint.HolderOf(ctx, p)
	info, perr := endpoint.ProbePaths(ctx, addr, p)
	var mismatch *client.StoreMismatchError
	if errors.As(perr, &mismatch) {
		return "", p, perr
	}
	if perr == nil {
		run := r.instance
		switch {
		case run == "":
			run = info.Instance
		case info.Instance != run:
			return "", p, fmt.Errorf("restart: autodoc %s at %s is not the run asked about: %w", info.Version, addr, client.ErrInstanceChanged)
		}
		if run == "" {
			return "", p, fmt.Errorf("restart: autodoc %s at %s does not say which run it is, so it cannot be stopped by name", info.Version, addr)
		}
		// until this build answers, another client only dials; a handoff that cannot be written
		// fails open, as the TUI's does
		_ = session.WriteHandoff()
		defer session.RemoveHandoff()
		if err := stopDaemon(ctx, addr, info.Protocol, run); err != nil {
			return "", p, fmt.Errorf("restart: stopping autodoc %s at %s: %w", info.Version, addr, err)
		}
		if info.PID > 0 && !r.waitGone(ctx, info.PID) {
			return "", p, fmt.Errorf("restart: autodoc %s (pid %d) has not stopped after %s", info.Version, info.PID, restartExitWait)
		}
	}
	if err := session.Connect(ctx); err != nil {
		var mismatch *client.MismatchError
		if errors.As(err, &mismatch) {
			return "", p, fmt.Errorf("restart: the daemon that answers is not this build: %w", err)
		}
		return "", p, err
	}
	return session.Address(), p, nil
}

// runRestartDaemon is --print-daemon --restart --instance ID --serves P: the restart another
// program asks for, of the run it asked its user about, and only into a build that serves it.
// Nothing is stopped unless this build, the one that starts next, serves protocol serves
// (errNotServed), and nothing unless the daemon holding the store is still the run instance
// (client.ErrInstanceChanged). The check of serves is made here, in the run that stops, so a binary
// replaced since the caller last looked is the one that is checked. It prints the daemon that
// answers afterwards, as --print-daemon does.
func runRestartDaemon(ctx context.Context, configPath, instance string, serves int64, out io.Writer) error {
	if serves < rpc.MinProtocol || serves > rpc.Protocol {
		return fmt.Errorf("%w: it serves %d to %d, and %d was asked for", errNotServed, rpc.MinProtocol, rpc.Protocol, serves)
	}
	e, err := endpoint.Load(configPath)
	if err != nil {
		return err
	}
	r := restarter{
		spawn:    func() (string, error) { return spawnFor(e) },
		waitGone: func(ctx context.Context, pid int64) bool { return client.WaitGone(ctx, pid, restartExitWait) },
		instance: instance,
	}
	addr, p, err := r.restart(ctx, e)
	if err != nil {
		return err
	}
	return printDaemon(ctx, addr, p, out)
}

// spawnFor starts e's daemon, as SpawnServe does, in e's state directory.
func spawnFor(e *endpoint.Endpoints) (string, error) {
	dir, err := e.StateDir()
	if err != nil {
		return "", err
	}
	return client.SpawnServe(e.ConfigPath, dir)
}

// stopDaemon asks the daemon at addr to shut down while it is the run instance, over a connection
// declaring its own protocol: the shutdown follows that connection's own hello, and only when the
// hello names instance (client.StopInstance).
func stopDaemon(ctx context.Context, addr string, protocol int64, instance string) error {
	cli, err := golibrpc.Dial(ctx, addr, msgpackrpc.New(nil), golibrpc.ClientNetwork(ipc.Network), golibrpc.WithConnDialer(ipc.RPCDialer))
	if err != nil {
		return err
	}
	defer cli.Close()
	return client.StopInstance(ctx, cli, protocol, restartClientName, instance)
}
