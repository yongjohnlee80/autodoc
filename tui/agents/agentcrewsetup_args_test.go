package agents

import (
	"slices"
	"testing"
)

// TestCrewSetupAsksForNoAgentServerWhereTheWindowCantRunOne: the window's crew setup asks for no
// agent server exactly where it can't run one (CanRunAgentServers false, the window on a system
// without process groups), so a Codex agent there starts without the server that would refuse its
// start; elsewhere it asks as before.
func TestCrewSetupAsksForNoAgentServerWhereTheWindowCantRunOne(t *testing.T) {
	args, err := CrewSetupArgs("", "codex", t.TempDir(), "/x/autodoc", nil)
	if err != nil {
		t.Fatal(err)
	}
	if asks := slices.Contains(args, "--no-agent-server"); asks == CanRunAgentServers {
		t.Fatalf("crew setup's arguments %q: --no-agent-server %v, want it exactly where the window can't run an agent's server (can: %v)", args, asks, CanRunAgentServers)
	}
	if args[len(args)-2] != "--mail-via" || args[len(args)-1] != "mcp" {
		t.Fatalf("crew setup's arguments %q: want --mail-via mcp last, as before", args)
	}
}

// TestCrewSetupIsToldTheAgentsCommandWords: the window's crew setup is told the words of the
// agent's command as one JSON list (--command-words), each word whole, a blank or a quote in it
// kept, when the window can say them; with none to say it names no words at all, so the setup adds
// no flag a command might already carry. --mail-via mcp stays last.
func TestCrewSetupIsToldTheAgentsCommandWords(t *testing.T) {
	args, err := CrewSetupArgs("", "opencode", t.TempDir(), "/x/autodoc", []string{"opencode", "--model", `a "b" c`})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(args, "--command-words")
	if i < 0 || i+1 >= len(args) || args[i+1] != `["opencode","--model","a \"b\" c"]` {
		t.Fatalf("crew setup's arguments %q: want --command-words and the words as a JSON list", args)
	}
	if args[len(args)-2] != "--mail-via" || args[len(args)-1] != "mcp" {
		t.Fatalf("crew setup's arguments %q: want --mail-via mcp last, as before", args)
	}
	for name, none := range map[string][]string{"nil": nil, "empty": {}} {
		args, err := CrewSetupArgs("", "opencode", t.TempDir(), "/x/autodoc", none)
		if err != nil || slices.Contains(args, "--command-words") {
			t.Errorf("%s words: arguments %q, %v; want no --command-words", name, args, err)
		}
	}
}
