package tui

import (
	"slices"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// TestTheWindowTellsACrewSetupItsAgentsCommand: a crew agent's start tells its setup the words of
// the agent's command, its own CLI first, so the setup knows what the command already carries
// before it adds a flag of its own (an OpenCode's --standalone, which OpenCode refuses twice, and
// together with --server). A profile set to a kind whose command runs a wrapper of another name
// tells none: its words say nothing of what the CLI is given.
func TestTheWindowTellsACrewSetupItsAgentsCommand(t *testing.T) {
	a, c, _ := crewAgents(t, `[{"name":"Own","command":"opencode --model haiku","codename":"own"},`+
		`{"name":"Wrapped","command":"wrapped --model haiku","kind":"opencode","codename":"wrapped"}]`)
	run := seamsOf(a).agentSetupRun
	type asked struct {
		kind    string
		command []string
	}
	var asks []asked
	seamsOf(a).agentSetupRun = func(kind, dir string, command, environ []string) (crew.Setup, error) {
		asks = append(asks, asked{kind, command})
		return run(kind, dir, command, environ)
	}
	for i, want := range []struct {
		codename string
		command  []string
	}{
		{"own", []string{"opencode", "--model", "haiku"}},
		{"wrapped", nil},
	} {
		p, ok := a.Profile(want.codename)
		if !ok {
			t.Fatalf("no profile %q", want.codename)
		}
		instance, err := a.StartInstance(p)
		if err != nil {
			t.Fatal(err)
		}
		awaitStart(t, c, instance)
		if len(asks) != i+1 {
			t.Fatalf("%s: %d setups asked, want %d", want.codename, len(asks), i+1)
		}
		got := asks[i]
		if got.kind != crew.KindOpenCode || !slices.Equal(got.command, want.command) || (got.command == nil) != (want.command == nil) {
			t.Errorf("%s: its setup was asked for kind %q with the command %q, want opencode with %q", want.codename, got.kind, got.command, want.command)
		}
	}
}
