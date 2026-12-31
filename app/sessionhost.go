package app

import (
	"context"
	"os"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/endpoint"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	tuicrew "github.com/yongjohnlee80/autodoc/tui/crew"
)

// sessionHostName is what a host's hello says.
const sessionHostName = "autodoc-session"

// runSessionHost is --session-host: it holds the terminals of session id until the session ends,
// and with a scope its crew's scope, on the daemon of configPath: it uses one that answers, and starts none.
// Whoever started it reads its standard output up to the word that it is ready.
func runSessionHost(ctx context.Context, configPath, id, product, scope, agentDir string) error {
	e, err := endpoint.Load(configPath)
	if err != nil {
		return err
	}
	if err := e.MakeStateDir(); err != nil {
		return err
	}
	dir, err := e.StateDir()
	if err != nil {
		return err
	}
	o := sessionhost.Options{Session: id, Product: product}
	if scope != "" {
		p, err := e.Paths()
		if err != nil {
			return err
		}
		// not the window's name: a window is held to its own protocol, and a host outlives updates
		s := client.NewSession(p.Socket, nil).As(sessionHostName).ForPaths(p)
		defer s.Close()
		o.Daemon, o.Scope = s, scope
		if agentDir != "" {
			o.Alone = func(ctx context.Context, a sessionhost.Alone) { tuicrew.Background(ctx, a, a.Scope(), agentDir) }
		}
		if o.Proc, err = crew.ProcRef(os.Getpid()); err != nil {
			o.Proc = "" // this system names no process: the daemon says whether it needs one
		}
	}
	ready := os.Stdout
	os.Stdout = os.Stderr // a pipe that goes with whoever started this
	return sessionhost.Run(ctx, dir, o, ready)
}
