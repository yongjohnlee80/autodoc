// Package agentserver runs a crew agent's own server beside the agent: its setup's Server, a Codex
// agent's own app-server with the crew MCP server on its command line. Whoever runs the agent runs it,
// a window or a session's own process (internal/sessionhost), with no orphan left: it is started
// before the agent's CLI, in a process group of its own, its pid in the agent folder's PidFile; the CLI
// starts once its socket is there; it is stopped when the CLI ends or fails to start; and when it ends
// first, the CLI's terminal is closed, so the CLI ends and its session with it. Who dies without that
// leaves its server: the next start in that folder stops it first, by its pid file, when that
// process's command line still names the folder's socket.
package agentserver

import "time"

// PidFile is the agent server's pid, in the agent folder (0700). Never in its crew folder
// (crew.ContextDir): that holds the session contexts alone, one file per session, and a file of
// anything else there is read as one more context, so `autodoc crew` and `mail` in the folder
// refused with "several session contexts".
const PidFile = ".autodoc-server.pid"

// LegacyPidFile is where builds before it kept PidFile, in the crew folder: a start stops the server
// it names, as it does PidFile's, and removes it, so a folder those builds wrote reads its one context
// again.
const LegacyPidFile = ".autodoc-crew/server.pid"

// Plan is a server to start: its program and arguments, the socket it listens on, and how long it may
// take to. A Plan of no Argv is no server.
type Plan struct {
	Argv   []string
	Socket string
	Ready  time.Duration
}

// Process is an agent's CLI in its terminal.
type Process interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Resize(rows, cols int) error
	Close() error
	Wait() (int, error)
}
