//go:build linux || darwin

package tui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/golib/tui"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

// recordingShell is a user's shell that, its tty raw, appends every byte it is sent to report: every
// terminal tab runs one, so report is what any tab's program got.
func recordingShell(t *testing.T) (shell, report string) {
	t.Helper()
	dir := t.TempDir()
	shell, report = filepath.Join(dir, "recording-shell"), filepath.Join(dir, "report")
	script := "#!/bin/sh\nstty raw -echo\nprintf 'ready\\r\\n'\nexec cat >> " + agents.ShellQuote(report) + "\n"
	if err := os.WriteFile(shell, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return shell, report
}

func ctrlTab(back bool) tui.KeyEvent {
	mods := tui.ModCtrl
	if back {
		mods |= tui.ModShift
	}
	return tui.KeyEvent{Kind: tui.KeyPress, Code: tui.KeyTab, Mods: mods}
}

// TestCtrlTabMovesBetweenTheTerminalsTabs (v0.3.1): three shells, the newest's tab showing.
// Ctrl+Tab goes round to the first, Ctrl+Shift+Tab back to the last, each tab keeping the keyboard,
// in input and Normal mode alike, and no program gets either key. Ctrl+\ then Ctrl+Tab sends it to
// the shell, and the tab stays. With one shell, or the keyboard on the page, it does nothing (the
// command run on the loop: a key that does nothing has no effect to wait on).
func TestCtrlTabMovesBetweenTheTerminalsTabs(t *testing.T) {
	shell, report := recordingShell(t)
	_, r := runTUIWithShell(t, shell, nil)
	r.leader(t, '`')
	r.s.WaitFor(t, "the terminal's keyboard", func(string) bool { return r.focused("terminalView") })
	if moved := onLoop(r, func() bool {
		p, _ := r.h.terminals.panel()
		was := p.Active()
		r.h.cyclePanelTab(1)
		return p.Active() != was || !r.h.paneHasKeyboard("terminalView") // on the loop already: never r.focused
	}); moved {
		t.Fatal("Ctrl+Tab with one shell moved the tab or the keyboard")
	}
	onLoop(r, func() bool { r.h.terminals.newShell(); r.h.terminals.newShell(); return true })
	waitShellStarted(t, r, 3) // the shells running, so what is typed reaches them
	tabs := func() []terminal.TerminalTabID {
		return onLoop(r, func() []terminal.TerminalTabID {
			p, _ := r.h.terminals.panel()
			var ids []terminal.TerminalTabID
			for _, tab := range p.Tabs() {
				ids = append(ids, tab.ID)
			}
			return ids
		})
	}
	active := func() terminal.TerminalTabID {
		return onLoop(r, func() terminal.TerminalTabID { p, _ := r.h.terminals.panel(); return p.Active() })
	}
	r.s.WaitFor(t, "three shells, the newest showing", func(string) bool {
		ids := tabs()
		return len(ids) == 3 && active() == ids[2] && r.focused("terminalView")
	})
	ids := tabs()
	to := func(key tui.KeyEvent, want terminal.TerminalTabID, what string) {
		t.Helper()
		r.keys(t, key)
		r.s.WaitFor(t, what, func(string) bool { return active() == want && r.focused("terminalView") })
	}
	to(ctrlTab(false), ids[0], "Ctrl+Tab round to the first shell")
	to(ctrlTab(false), ids[1], "Ctrl+Tab to the second")
	to(ctrlTab(true), ids[0], "Ctrl+Shift+Tab back to the first")
	to(ctrlTab(true), ids[2], "Ctrl+Shift+Tab round to the last")
	r.keys(t, decltest.Ctrl('t'))                         // Normal mode
	to(ctrlTab(false), ids[0], "Ctrl+Tab in Normal mode") // the last's mode is its own: the first's is input
	r.keys(t, decltest.Type("x")...)
	r.s.WaitFor(t, "x typed", func(string) bool { return len(reported(report)) > 0 })
	if got := reported(report); got != "x" {
		t.Fatalf("the shells got %q, want only the x typed: Ctrl+Tab reached a program", got)
	}
	r.keys(t, decltest.Ctrl('\\'), ctrlTab(false))
	r.s.WaitFor(t, "Ctrl+Tab sent through", func(string) bool { return len(reported(report)) > 1 })
	if active() != ids[0] {
		t.Error("Ctrl+\\ then Ctrl+Tab moved the tab")
	}
	onLoop(r, func() bool { r.h.focusEditor(); return true })
	r.s.WaitFor(t, "the page's keyboard", func(string) bool { return r.focused("editor") })
	if moved := onLoop(r, func() bool { r.h.cyclePanelTab(1); p, _ := r.h.terminals.panel(); return p.Active() != ids[0] }); moved {
		t.Error("Ctrl+Tab with the keyboard on the page moved the terminal's tab")
	}
}

// TestCtrlTabMovesBetweenTheAgentsTabs: two agents running, the second's tab showing. Ctrl+Tab goes
// round to the first, as Go to › would (the agents' selected agent follows), and Ctrl+Shift+Tab
// back.
func TestCtrlTabMovesBetweenTheAgentsTabs(t *testing.T) {
	agent, _ := recordingAgent(t, true)
	_, r, _ := runAgentTUI(t, t.TempDir(), []agents.AgentProfile{
		{Name: "one", Command: agents.ShellQuote(agent), Codename: "one"},
		{Name: "two", Command: agents.ShellQuote(agent), Codename: "two"},
	}, "one")
	onLoop(r, func() bool { r.h.agents.ToggleAgent(); return true })
	r.waitWithin(t, "one running", agentStartWait, func() bool { return onLoop(r, func() bool { return r.h.agents.Snapshot().Running == "one" }) })
	onLoop(r, func() bool { r.h.agents.OpenAgentProfiles(); r.h.agents.UseAgent(1); return true })
	selected := func() string { return onLoop(r, func() string { return r.h.agents.Snapshot().Selected }) }
	r.s.WaitFor(t, "two running, its tab showing", func(string) bool { return selected() == "two" && r.focused("agentView") })
	r.keys(t, ctrlTab(false))
	r.s.WaitFor(t, "Ctrl+Tab round to one", func(string) bool { return selected() == "one" && r.focused("agentView") })
	r.keys(t, ctrlTab(true))
	r.s.WaitFor(t, "Ctrl+Shift+Tab back to two", func(string) bool { return selected() == "two" && r.focused("agentView") })
}

// TestATabLeftWhileItsAgentStartsIsNotShownAgain: a start lands on the loop, after its tab was shown. A
// user who has gone to another agent's tab by then stays there, and the agent runs in its own.
func TestATabLeftWhileItsAgentStartsIsNotShownAgain(t *testing.T) {
	agent, _ := recordingAgent(t, true)
	_, r, _ := runAgentTUI(t, t.TempDir(), []agents.AgentProfile{
		{Name: "one", Command: agents.ShellQuote(agent), Codename: "one"},
		{Name: "two", Command: agents.ShellQuote(agent), Codename: "two"},
	}, "one")
	onLoop(r, func() bool { r.h.agents.ToggleAgent(); return true })
	r.waitWithin(t, "one running", agentStartWait, func() bool { return onLoop(r, func() bool { return r.h.agents.Snapshot().Running == "one" }) })
	shown := onLoop(r, func() [2]string { // in one turn of the loop, so the start can't land between
		one := r.h.agents.Snapshot().Instances["one"].Tab
		r.h.agents.OpenAgentProfiles()
		r.h.agents.UseAgent(1)
		first := r.h.agents.Snapshot().Selected
		r.h.agents.GoToTab(one)
		return [2]string{first, r.h.agents.Snapshot().Selected}
	})
	if shown != [2]string{"two", "one"} {
		t.Fatalf("shown as two starts, and after going to one: %q", shown)
	}
	r.waitWithin(t, "two running", agentStartWait, func() bool {
		return onLoop(r, func() bool { return r.h.agents.Snapshot().Instances["two"].Running })
	})
	if at := onLoop(r, func() string { return r.h.agents.Snapshot().Selected }); at != "one" {
		t.Errorf("two's start landed, and the tab showing is %q; want one, where the user went", at)
	}
}

// TestNextTabGoesRoundPastClosingTabs: the tab a step away, round both ways; a tab closing is passed
// over; with fewer than two open, or the active one closing, none.
func TestNextTabGoesRoundPastClosingTabs(t *testing.T) {
	tab := func(id string, closing bool) terminal.TerminalTab {
		return terminal.TerminalTab{ID: terminal.TerminalTabID(id), Closing: closing}
	}
	abc := []terminal.TerminalTab{tab("a", false), tab("b", true), tab("c", false), tab("d", false)}
	for _, c := range []struct {
		tabs   []terminal.TerminalTab
		active string
		step   int
		want   string
	}{
		{abc, "a", 1, "c"},  // b closing: passed over
		{abc, "d", 1, "a"},  // round
		{abc, "a", -1, "d"}, // round back
		{abc, "c", -1, "a"}, // back past b
		{abc, "b", 1, ""},   // the active one closing: none
		{abc, "z", 1, ""},   // the active one gone: none
		{[]terminal.TerminalTab{tab("a", false)}, "a", 1, ""},                 // one tab
		{[]terminal.TerminalTab{tab("a", false), tab("b", true)}, "a", 1, ""}, // one open
	} {
		got, ok := tabAfter(c.tabs, terminal.TerminalTabID(c.active), c.step)
		if string(got) != c.want || ok != (c.want != "") {
			t.Errorf("tabAfter(%s, %+d) = %q %v, want %q", c.active, c.step, got, ok, c.want)
		}
	}
}
