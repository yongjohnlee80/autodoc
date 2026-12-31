//go:build !unix

package agentserver

import "errors"

// CanRun is false here: with no process groups to run an agent's own server in, a window asks for
// setups that need none (crew setup --no-agent-server), so a Codex agent starts as one with no folder
// of its own for a server does.
const CanRun = false

// Server is a crew agent's server where there are no process groups to run one in: none is started,
// so a setup that still names one refuses the agent's start.
type Server struct{}

func Start(Plan, string, []string) (*Server, error) {
	return nil, errors.New("a crew agent's server needs process groups, which this platform lacks")
}

func (s *Server) Stop() {}

func Bind(proc Process, _ *Server) Process { return proc }
