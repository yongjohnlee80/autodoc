package app

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/endpoint"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	tuicrew "github.com/yongjohnlee80/autodoc/tui/crew"
)

// sessionHostName is what a host's hello says.
const sessionHostName = "autodoc-session"

// runSessionHost is --session-host: it holds the terminals of session id until the session ends,
// and with a scope, or a folder of agents, its crew's scope, on the daemon of configPath: it uses one that answers, and starts none.
// Whoever started it reads its standard output up to the word that it is ready.
func runSessionHost(ctx context.Context, configPath, id, scope, agentDir string) error {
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
	o := sessionhost.Options{Session: id, Product: agents.HostProduct}
	if scope != "" || agentDir != "" {
		p, err := e.Paths()
		if err != nil {
			return err
		}
		// not the window's name: a window is held to its own protocol, and a host outlives updates
		s := client.NewSession(p.Socket, nil).As(sessionHostName).ForPaths(p)
		defer s.Close()
		o.Daemon, o.Scope = s, scope
		if agentDir != "" {
			o.Scopes = func() []string { return tuicrew.ListedScopes(agentDir) }
			o.Claimed = func(scope string) {
				if err := tuicrew.ListScope(agentDir, scope); err != nil {
					fmt.Fprintln(os.Stderr, "the scope", scope, "is not listed for a later session:", err)
				}
			}
			o.Alone = func(ctx context.Context, a sessionhost.Alone) {
				for a.Scope() == "" {
					select {
					// NOTE: timed, since the daemon may be away, and nobody has mail before there is a scope
					case <-time.After(time.Second):
					case <-ctx.Done():
						return
					}
				}
				tuicrew.Background(ctx, a, a.Scope(), agentDir)
			}
		}
		if o.Proc, err = crew.ProcRef(os.Getpid()); err != nil {
			o.Proc = "" // this system names no process: the daemon says whether it needs one
		}
	}
	ready := os.Stdout
	os.Stdout = os.Stderr // a pipe that goes with whoever started this
	return sessionhost.Run(ctx, dir, o, ready)
}
