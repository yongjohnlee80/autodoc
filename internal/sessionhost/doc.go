// Package sessionhost keeps a session's terminals running while no window shows them, in a process
// of its own (docs/decisions/sessions.md). A window attaches to it, shows its terminals and can go
// away, crash or be replaced; the programs go on.
//
//   - Host holds the terminals: each program, its pseudo-terminal and its screen. It serves one
//     window at a time, its attachment, and takes orders from that one alone. Another window can take
//     the session over: the old one is told, and lets go first.
//   - Window is a window's end of it. Each terminal it shows is golib's TerminalMirror: frames that
//     begin with the whole screen, then what the program writes, in one order.
//
// The host knows nothing of agents, workspaces or the crew: it runs the plan it is given. What it
// keeps of a terminal is in memory alone, and never written down.
//
// Concurrency: Host and Window are safe for concurrent use. A Host answers one connection's orders in
// their order. No lock is held while a connection or a pseudo-terminal is written to.
package sessionhost
