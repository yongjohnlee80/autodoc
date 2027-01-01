package app

import (
	"context"
	"os"

	"github.com/yongjohnlee80/autodoc/tui"
	"github.com/yongjohnlee80/golib/tui/term"
)

// runUI is --ui: AutoDoc's TUI (tui.Launch), attached to the local daemon, which it starts (once)
// when nothing answers on the socket. It opens workspace: one the daemon must have, checked before
// the TUI starts, or, when "", the one the TUI last entered. which is the session it opens in. dev, when set, reads the TUI's QML from
// that directory and follows it. window (--gui) runs the same UI in a window (runGUI).
//
// debug (--debug) records the input and event stream to one file, the window's and
// the TUI's both: the recorder is handed to whichever UI runs, and its owner
// closes it when the UI exits, which flushes. A recording that could not be
// written whole fails the command. profile (--profile, or AUTODOC_PROFILE) runs a memory monitor
// beside the UI, closed with the recording.
func runUI(ctx context.Context, configPath, dev, workspace string, which sessionFlags, window bool, b build, debug *debugFlag, profile *profileFlag) error {
	which.next = os.Getenv(tui.EnvSessionNext)
	_ = os.Unsetenv(tui.EnvSessionNext) // it is this start's alone, and no program's that is started here
	in, err := which.open(ctx, configPath, workspace)
	if err != nil {
		return err
	}
	o := launchOptions(configPath, dev, in.workspace, b)
	o.Session, o.SessionFrom, o.SessionAgents, o.SessionInstead = in.id, in.from, in.agents, in.instead
	o.WorkspaceGone = in.gone
	mode := "ui"
	if window {
		mode = "gui"
	}
	prof, err := startProfile(ctx, profile, mode, os.Stderr)
	if err != nil {
		return err
	}
	var dbg *debugRecording
	if debug.given {
		path := debug.path
		if path == "" {
			path = defaultDebugPath()
		}
		f, rec, err := openDebugRecording(path)
		if err != nil {
			return finishRun(err, prof)
		}
		o.DebugRecorder = rec
		dbg = &debugRecording{f: f, rec: rec}
	}
	o.Profiler = prof.p
	owned := []owner{dbg, prof}
	if window {
		return runGUI(ctx, o, b.guiDrawn, owned)
	}
	return afterRun(finishRun(tui.Launch(ctx, o), owned...), "")
}

// launchOptions are the UI's, either build's: a page Open in browser writes draws its Vega-Lite
// charts as --export does (chartSVG, exportchart_on.go and exportchart_off.go).
func launchOptions(configPath, dev, workspace string, b build) tui.LaunchOptions {
	return tui.LaunchOptions{ConfigPath: configPath, Dev: dev, Workspace: workspace, Version: b.version, BuildDate: b.buildDate, Registrations: b.reg.Tables(),
		TermOptions: terminalOptions(), Chart: chartSVG}
}

// terminalOptions open AutoDoc's terminal: the platform's (termOptions); the clipboard read
// through the terminal, OSC 52's, on by default (docs/decisions/editor.md#reading-the-clipboard-in-a-terminal):
// a terminal that ignores it costs one wait a session; and a panel moved by a plain drag of its
// title row and resized by one of its border, as a window's are
// (docs/decisions/editor.md#fonts-zoom-and-floating-panels).
func terminalOptions() []term.Option {
	return append(termOptions(), term.WithClipboardRead(), term.WithFrameDrag())
}
