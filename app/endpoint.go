package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/endpoint"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// runPrintEndpoint is --print-endpoint: one line, "unix\t<address>", for a client that dials the
// daemon itself (AutoVim's Lua) and must find it as this binary does, not by rules of its own: the
// config's socket, or the socket of the daemon already serving this config's store (its
// lease-info, confirmed by a probe). With ensure it first makes sure a daemon answers, starting one
// through the same Session.Connect the TUI and --call use, restart handoffs and all; a daemon of
// another protocol answers too, and the client's own hello finds the mismatch. A daemon that
// answers for another store is refused either way (client.StoreMismatchError).
func runPrintEndpoint(ctx context.Context, configPath string, ensure bool, out io.Writer) error {
	addr, p, err := daemonAddr(ctx, configPath, ensure)
	if err != nil {
		return err
	}
	if !ensure {
		// what answers on the socket must be this store's daemon: a config that changed its
		// data_dir but kept its socket would otherwise send its client to the old store
		var mismatch *client.StoreMismatchError
		if _, err := endpoint.ProbePaths(ctx, addr, p); errors.As(err, &mismatch) {
			return err
		}
	}
	_, err = fmt.Fprintf(out, "unix\t%s\n", addr)
	return err
}

// daemonAddr is where the daemon serving this config's store answers, and the store's paths: the
// config's socket, or the one its lease-info names. With ensure a daemon is first made to answer
// there, started when none does.
func daemonAddr(ctx context.Context, configPath string, ensure bool) (string, endpoint.Paths, error) {
	e, err := endpoint.Load(configPath)
	if err != nil {
		return "", endpoint.Paths{}, err
	}
	// only the paths this mode reads: the state directory is --ensure's alone
	sock, err := e.Socket()
	if err != nil {
		return "", endpoint.Paths{}, err
	}
	storePath, err := e.Store()
	if err != nil {
		return "", endpoint.Paths{}, err
	}
	p := e.WithStore(endpoint.Paths{Socket: sock, Store: storePath})
	addr := endpoint.HolderOf(ctx, p)
	if !ensure {
		return addr, p, nil
	}
	stateDir, err := e.StateDir()
	if err != nil {
		return "", endpoint.Paths{}, err
	}
	session := client.NewSession(sock, func() (string, error) { return client.SpawnServe(e.ConfigPath, stateDir) }).As(rpc.CLIName).
		UseHandoffs(stateDir).ForPaths(p)
	var mismatch *client.MismatchError
	if err := session.Connect(ctx); err != nil && !errors.As(err, &mismatch) && session.Stale() == nil {
		return "", endpoint.Paths{}, err
	}
	addr = session.Address()
	session.Close()
	return addr, p, nil
}

// daemonJSON is --print-daemon's line: the daemon serving this config's store, as its hello
// described it (rpc.ProbeInfo), and the address it answered at.
type daemonJSON struct {
	Address     string `json:"address"`
	StoreID     string `json:"store_id"`
	Engine      string `json:"engine"`
	Schema      string `json:"schema"`
	Instance    string `json:"instance"`
	PID         int64  `json:"pid"`
	Version     string `json:"version"`
	Protocol    int64  `json:"protocol"`
	MinProtocol int64  `json:"min_protocol"`
}

// runPrintDaemon is --print-daemon: one JSON object naming the daemon that serves this config's
// store, found as --print-endpoint finds it, for a program that must know which run it is about to
// dial (its instance) and what it speaks (its protocols). With ensure a daemon is started first
// when none answers. With none answering there is nothing to print, and that is the error.
func runPrintDaemon(ctx context.Context, configPath string, ensure bool, out io.Writer) error {
	addr, p, err := daemonAddr(ctx, configPath, ensure)
	if err != nil {
		return err
	}
	return printDaemon(ctx, addr, p, out)
}

// printDaemon probes the daemon at addr, which must serve the store p names, and prints it.
func printDaemon(ctx context.Context, addr string, p endpoint.Paths, out io.Writer) error {
	info, err := probeDaemon(ctx, addr, p)
	if err != nil {
		return err
	}
	return writeDaemon(out, addr, info)
}

// probeDaemon asks the daemon at addr, which must serve the store p names, who it is.
func probeDaemon(ctx context.Context, addr string, p endpoint.Paths) (rpc.ProbeInfo, error) {
	info, err := endpoint.ProbePaths(ctx, addr, p)
	var mismatch *client.StoreMismatchError
	if err == nil || errors.As(err, &mismatch) {
		return info, err
	}
	return info, fmt.Errorf("no daemon serves this store at %s: %w", addr, err)
}

// writeDaemon prints the daemon at addr, as info describes it: --print-daemon's line.
func writeDaemon(out io.Writer, addr string, info rpc.ProbeInfo) error {
	return json.NewEncoder(out).Encode(daemonJSON{Address: addr, StoreID: info.StoreID, Engine: info.Engine, Schema: info.Schema,
		Instance: info.Instance, PID: info.PID, Version: info.Version, Protocol: info.Protocol, MinProtocol: info.MinProtocol})
}
