package tui

import (
	"errors"
	"slices"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/golib/tui/pty"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

// retryTab starts codename's tab again as the terminal's Enter does: its starter (runAgent), off
// the agents' own start. It answers the starter's error.
func retryTab(t *testing.T, a *agents.Agents, c *identityHost, codename string) error {
	t.Helper()
	in, ok := a.Snapshot().Instances[codename]
	if !ok {
		t.Fatalf("no %s instance", codename)
	}
	return c.panel.Start(in.Tab)
}

// TestARetryAfterAFailedCrewStartSpawnsNothing: a crew agent whose program failed to start has
// its session ended and its context cleared; a retry of its tab (the terminal's Enter) is refused
// as a crew start the window didn't set up, with why the last one failed, and spawns nothing. Started from
// the panel, with the cause gone, it runs, and says nothing of it.
func TestARetryAfterAFailedCrewStartSpawnsNothing(t *testing.T) {
	a, c, w := startingCrewAgents(t, oneTwo)
	spawns := 0
	why := errors.New("no such program")
	seamsOf(a).setAgentSpawn(func(pty.Cmd) (terminal.TerminalProcess, error) {
		spawns++
		return nil, why
	})
	p, _ := a.Profile("one")
	if _, err := a.StartInstance(p); err != nil {
		t.Fatal(err)
	}
	if spawns != 1 || calledTimes(w, "crew.exit") != 1 {
		t.Fatalf("spawns %d, crew.exit %d: want the start failed and its session ended", spawns, calledTimes(w, "crew.exit"))
	}
	if err := retryTab(t, a, c, "one"); !errors.Is(err, agents.ErrCrewStartHere) {
		t.Fatalf("the retry answered %v, want ErrCrewStartHere", err)
	} else if !errors.Is(err, why) {
		t.Errorf("the retry answered %v, with no word of why it did not start", err)
	}
	if spawns != 1 {
		t.Fatalf("the retry spawned (%d spawns): it started under the ended session's context", spawns)
	}
	seamsOf(a).setAgentSpawn(func(pty.Cmd) (terminal.TerminalProcess, error) { return newFakeTerminal(), nil })
	if _, err := a.StartInstance(p); err != nil {
		t.Fatal(err)
	}
	if in := a.Snapshot().Instances["one"]; !in.Running || in.Refusal != nil {
		t.Errorf("started again: running %v, refusal %v", in.Running, in.Refusal)
	}
}

// TestASetupThatFailsIsSaidInItsTab: a crew agent whose setup fails has nothing registered or spawned, and its
// tab says why, at once and when asked again. Started once the setup works, it runs.
func TestASetupThatFailsIsSaidInItsTab(t *testing.T) {
	a, c, w := startingCrewAgents(t, oneTwo)
	setup, why := seamsOf(a).agentSetupRun, errors.New("crew setup: exit status 1")
	seamsOf(a).agentSetupRun = func(string, string, string, []string, []string) (crew.Setup, error) { return crew.Setup{}, why }
	p, _ := a.Profile("one")
	instance, err := a.StartInstance(p)
	if err != nil {
		t.Fatal(err)
	}
	awaitStart(t, c, instance)
	tab := string(instance.State().Tab)
	if want := []string{tab + ": " + why.Error()}; !slices.Equal(c.panel.reported, want) || !errors.Is(instance.State().Refusal, why) {
		t.Errorf("the tab said %q, refusal %v; want %q", c.panel.reported, instance.State().Refusal, want)
	}
	if n := calledTimes(w, "crew.register"); n != 0 || instance.State().Running {
		t.Errorf("registered %d times, running %v; want neither", n, instance.State().Running)
	}
	if err := retryTab(t, a, c, "one"); !errors.Is(err, why) {
		t.Errorf("asked again, the tab says %v, want %v", err, why)
	}
	seamsOf(a).agentSetupRun = setup
	if instance, err = a.StartInstance(p); err != nil {
		t.Fatal(err)
	}
	awaitStart(t, c, instance)
	if st := instance.State(); !st.Running || st.Refusal != nil {
		t.Errorf("started again: running %v, refusal %v", st.Running, st.Refusal)
	}
}

// TestARetryAfterACrewAgentExitedSpawnsNothing: a crew agent's program exits, its session ending
// with it; a retry of its tab (the terminal's Enter) is refused as a crew start the window didn't
// set up, and spawns nothing: a next start is the window's, which registers a new session.
func TestARetryAfterACrewAgentExitedSpawnsNothing(t *testing.T) {
	a, c, _ := startingCrewAgents(t, oneTwo)
	spawns := 0
	seamsOf(a).setAgentSpawn(func(pty.Cmd) (terminal.TerminalProcess, error) {
		spawns++
		return newFakeTerminal(), nil
	})
	p, _ := a.Profile("one")
	if _, err := a.StartInstance(p); err != nil {
		t.Fatal(err)
	}
	in := a.Snapshot().Instances["one"]
	if spawns != 1 || !in.Running {
		t.Fatalf("spawns %d running %v: want it running", spawns, in.Running)
	}
	c.panel.configs[in.Tab].Exited(0)
	if err := retryTab(t, a, c, "one"); !errors.Is(err, agents.ErrCrewStartHere) {
		t.Fatalf("the retry answered %v, want ErrCrewStartHere", err)
	}
	if spawns != 1 {
		t.Fatalf("the retry spawned (%d spawns): it started under the exited session's context", spawns)
	}
}
