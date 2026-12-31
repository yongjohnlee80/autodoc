//go:build linux || darwin

// Unix only: Ctrl+Z here is POSIX job control (SIGTSTP stops a program, SIGCONT resumes it), which a
// Windows console does not have.

package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

// suspendingAgent is an agent CLI as Claude Code is: its tty raw, it reads a key at a time, stops
// itself on Ctrl+Z (0x1A) after saying so, stops on s as a suspend from elsewhere would and says it
// resumed once continued, exits 3 on e (its tab stays, the program gone), and echoes any other key
// as got-<key>.
func suspendingAgent(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "suspending-agent")
	script := `#!/bin/sh
stty raw -echo
printf 'ready\r\n'
while :; do
  c=$(dd bs=1 count=1 2>/dev/null)
  case "$c" in
    "$(printf '\032')") printf 'suspending\r\n'; kill -STOP $$ ;;
    s) printf 'stopping\r\n'; kill -STOP $$; printf 'resumed\r\n' ;;
    q) exit 0 ;;
    e) exit 3 ;;
    *) printf 'got-%s\r\n' "$c" ;;
  esac
done
`
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// runSuspendingAgent runs the agents panel on suspendingAgent, its keyboard there.
func runSuspendingAgent(t *testing.T) *running {
	t.Helper()
	agent := suspendingAgent(t)
	_, r, _ := runAgentTUI(t, t.TempDir(), []agents.AgentProfile{{Name: "heron", Command: agents.ShellQuote(agent), Codename: "heron"}}, "heron")
	onLoop(r, func() bool { r.h.agents.ToggleAgent(); return true })
	r.waitAgentRunning(t)
	r.waitAgentSays(t, "ready")
	r.s.WaitFor(t, "the agent's keyboard", func(string) bool { return r.focused("agentView") })
	return r
}

// Ctrl+Z never reaches an agent's CLI (its hostKeys keep it): a CLI that would stop itself on it runs
// on, and the next key reaches it.
func TestCtrlZNeverReachesAnAgentsCLI(t *testing.T) {
	r := runSuspendingAgent(t)
	r.keys(t, decltest.Ctrl('z'))
	r.keys(t, decltest.Type("x")...)
	r.s.WaitForText(t, "got-x")
	if strings.Contains(r.s.String(), "suspending") {
		t.Fatalf("Ctrl+Z reached the agent's CLI:\n%s", r.s.String())
	}
}

// Ctrl+Z never reaches a shell's program either: cat, which the tty would stop on it, still prints
// the line typed after it, and no ^Z was sent.
func TestCtrlZNeverReachesAShellsProgram(t *testing.T) {
	_, r := runShellTUI(t, nil)
	catInTheTerminal(t, r)
	r.keys(t, decltest.Ctrl('z'))
	r.keys(t, decltest.Type("after-ctrl-z\r")...)
	r.s.WaitFor(t, "cat printed the line", catPrinted("after-ctrl-z"))
	if sc := r.s.String(); strings.Contains(sc, "^Z") || strings.Contains(sc, "Stopped") {
		t.Fatalf("Ctrl+Z reached the shell's program:\n%s", sc)
	}
}

// wakeUntilResumed wakes the agent until it says that it runs again. It says that it is stopping
// before it stops, so on a busy machine the first SIGCONT can come too early, and is lost.
func wakeUntilResumed(t *testing.T, r *running, wake func()) {
	t.Helper()
	var last time.Time
	r.s.WaitFor(t, "resumed", func(screen string) bool {
		if strings.Contains(screen, "resumed") {
			return true
		}
		if time.Since(last) > 100*time.Millisecond {
			last = time.Now()
			wake()
		}
		return false
	})
}

// autodoc.agents.resume sends a stopped agent's CLI its SIGCONT and it runs again; a resume of one
// running disturbs nothing; an unknown agent is refused.
func TestAgentsResumeWakesAStoppedCLI(t *testing.T) {
	r := runSuspendingAgent(t)
	r.luaLoad(t, `
autodoc.command{ name = "wake", run = function(_, args)
  local ok, err = autodoc.agents.resume(args[1])
  autodoc.notify("resume " .. tostring(args[1]) .. " " .. tostring(ok) .. " " .. tostring(err))
end }`)
	r.keys(t, decltest.Type("s")...)
	r.s.WaitForText(t, "stopping")
	r.keys(t, decltest.Type("x")...) // typed while it is stopped: read once it runs again
	wakes := 0
	wake := func() {
		wakes++
		if err := r.luaRun("wake heron"); err != nil {
			t.Fatal(err)
		}
	}
	wakeUntilResumed(t, r, wake)
	r.s.WaitFor(t, "the resume told", func(string) bool { return r.noticed("resume heron true nil") })
	r.s.WaitForText(t, "got-x")
	resumed := func() int {
		return onLoop(r, func() int {
			n := 0
			for _, it := range r.h.noticeLog.Items {
				if strings.Contains(it.Text, "resume heron true nil") {
					n++
				}
			}
			return n
		})
	}
	r.s.WaitFor(t, "every wake so far told", func(string) bool { return resumed() == wakes })
	wake()
	r.s.WaitFor(t, "a running agent resumed", func(string) bool { return resumed() == wakes })
	r.keys(t, decltest.Type("y")...)
	r.s.WaitForText(t, "got-y")
	if err := r.luaRun("wake nobody"); err != nil {
		t.Fatal(err)
	}
	r.s.WaitFor(t, "an unknown agent refused", func(string) bool { return r.noticed("resume nobody nil unavailable") })
}

// panel.resume wakes the active tab of the panel in hand.
func TestPanelResumeWakesTheTabInHand(t *testing.T) {
	r := runSuspendingAgent(t)
	r.keys(t, decltest.Type("s")...)
	r.s.WaitForText(t, "stopping")
	wakeUntilResumed(t, r, func() { onLoop(r, func() bool { r.h.resumePanel(); return true }) })
}

// panel.resume with neither the terminal nor the agents open says so in a notice, and keeps no error.
func TestPanelResumeWithNoPanelOpenIsANotice(t *testing.T) {
	_, r := runShellTUI(t, nil)
	onLoop(r, func() bool { r.h.resumePanel(); return true })
	r.s.WaitFor(t, "the notice", func(string) bool {
		return r.noticed("Resume is the terminal's and the agents': open one first")
	})
	if errs := keptErrors(r); len(errs) != 0 {
		t.Fatalf("panel.resume with no panel open kept %v", errs)
	}
}

// exitedAgent runs the agents panel on suspendingAgent and has its CLI exit 3: the tab stays, its
// program gone, and the panel stays open.
func exitedAgent(t *testing.T) *running {
	t.Helper()
	r := runSuspendingAgent(t)
	r.keys(t, decltest.Type("e")...)
	r.s.WaitFor(t, "the agent exited", func(string) bool { return !r.agentRunningNow() })
	return r
}

// keptErrors is what the host keeps, for Run.
func keptErrors(r *running) []error {
	return onLoop(r, func() []error { r.h.mu.Lock(); defer r.h.mu.Unlock(); return append([]error(nil), r.h.errs...) })
}

// panel.resume on a tab whose program has gone keeps why, naming the panel's tab: the terminal
// refuses a signal with nothing running.
func TestPanelResumeOnAnExitedAgentKeepsWhy(t *testing.T) {
	r := exitedAgent(t)
	onLoop(r, func() bool { r.h.resumePanel(); return true })
	errs := keptErrors(r)
	if len(errs) != 1 || !errors.Is(errs[0], terminal.ErrTerminalNotRunning) || !strings.HasPrefix(errs[0].Error(), "waking the agent panel's tab: ") {
		t.Fatalf("panel.resume on an exited agent kept %v, want why, naming the agent panel's tab", errs)
	}
}

// panel.resume on an open panel with no tab says so in a notice, and keeps no error.
func TestPanelResumeOnAnEmptyPanelIsANotice(t *testing.T) {
	r := exitedAgent(t)
	onLoop(r, func() bool { return r.h.agents.RemoveInstance("heron") == nil })
	r.s.WaitFor(t, "its tab gone", func(string) bool {
		return onLoop(r, func() bool { tabs, ok := r.h.tabsOf("agentView"); return ok && tabs.Active() == "" })
	})
	onLoop(r, func() bool { r.h.resumePanel(); return true })
	r.s.WaitFor(t, "the notice", func(string) bool { return r.noticed("Resume has no tab to wake: the panel is empty") })
	if errs := keptErrors(r); len(errs) != 0 {
		t.Fatalf("panel.resume on an empty panel kept %v", errs)
	}
}
