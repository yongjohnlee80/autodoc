package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// TestTheWindowTellsACrewSetupItsAgentsCommand: a crew agent's start tells its setup the words of
// the agent's command, its own CLI first, so the setup knows what the command already carries
// before it adds a flag of its own (an OpenCode's --standalone, which OpenCode refuses twice, and
// together with --server). A profile whose command the window can't read as the CLI and its
// options alone (a variable first, a wrapper of another name, a launcher) tells none. Such an
// OpenCode starts only when its command says itself, where OpenCode reads it, how it is kept off
// the shared server (a variable, then opencode and --standalone; one that names its server with
// --server is said to the user): otherwise the start is
// refused before any setup is asked or any session registered, and a notice says what to do.
//
// Under PowerShell the CLI is told by the path of the file the line is bound to, not by the name
// as written (toldProgram): the file the setup asks is then the one the terminal starts.
func TestTheWindowTellsACrewSetupItsAgentsCommand(t *testing.T) {
	a, c, _ := crewAgents(t, `[{"name":"Own","command":"opencode --model haiku","codename":"own"},`+
		`{"name":"Says","command":"FOO=1 opencode --model haiku --standalone","kind":"opencode","codename":"says"},`+
		`{"name":"Wrapped","command":"wrapped --model haiku","kind":"opencode","codename":"wrapped"},`+
		`{"name":"Launched","command":"env -i HOME=/tmp opencode --model haiku","codename":"launched"},`+
		`{"name":"Served","command":"FOO=1 opencode --model haiku --server http://127.0.0.1:4096","kind":"opencode","codename":"served"},`+
		`{"name":"Rooted","command":"opencode --model haiku {root}","codename":"rooted"},`+
		`{"name":"Two","command":"opencode --model haiku && echo done","codename":"two"}]`)
	run := seamsOf(a).agentSetupRun
	type asked struct {
		kind    string
		command []string
	}
	var asks []asked
	seamsOf(a).agentSetupRun = func(kind, dir, workspace string, command, environ []string) (crew.Setup, error) {
		asks = append(asks, asked{kind, command})
		return run(kind, dir, workspace, command, environ)
	}
	for _, want := range []struct {
		codename string
		command  []string
		refused  bool
	}{
		{"own", []string{"opencode", "--model", "haiku"}, false},
		{"says", nil, false},
		{"served", nil, false},
		{"rooted", []string{"opencode", "--model", "haiku", "{root}"}, false}, // its fourth word is the workspace's root, filled in
		{"wrapped", nil, true},
		{"launched", nil, true},
		{"two", nil, true},
	} {
		p, ok := a.Profile(want.codename)
		if !ok {
			t.Fatalf("no profile %q", want.codename)
		}
		before, notes := len(asks), len(c.notes)
		instance, err := a.StartInstance(p)
		if err != nil {
			t.Fatal(err)
		}
		awaitStart(t, c, instance)
		if want.refused {
			if len(asks) != before {
				t.Errorf("%s: a setup was asked for a command the window can't read, want none", want.codename)
			}
			said := strings.Join(c.notes[notes:], "\n")
			if !strings.Contains(said, "did not start") || !strings.Contains(said, crew.OpenCodeStandalone) || strings.Contains(said, "HOME=/tmp") {
				t.Errorf("%s: the notices %q; want one saying it did not start and naming --standalone, with no word of its command", want.codename, said)
			}
			if state := instance.State(); state.Running || state.Starting {
				t.Errorf("%s: its state is %+v after a refused start, want neither running nor starting", want.codename, state)
			}
			continue
		}
		if len(asks) != before+1 {
			t.Fatalf("%s: %d setups asked, want one", want.codename, len(asks)-before)
		}
		got := asks[before]
		// the words told: the CLI (its name, or under PowerShell the file it is bound to), then the rest as written
		told := func(n int) bool {
			return len(got.command) >= n && len(want.command) >= n && n > 0 &&
				sameProgram(got.command[0], toldProgram(a, want.command[0])) && slices.Equal(got.command[1:n], want.command[1:n])
		}
		if want.codename == "rooted" {
			// told from the command the terminal runs: the root itself, never the profile's {root}
			if len(got.command) != 4 || !told(3) || got.command[3] == "" || strings.ContainsAny(got.command[3], "{}") {
				t.Errorf("rooted: its setup was asked with the command %q, want opencode --model haiku and the workspace's root", got.command)
			}
			continue
		}
		same := len(got.command) == len(want.command) && (len(want.command) == 0 || told(len(want.command)))
		if got.kind != crew.KindOpenCode || !same || (got.command == nil) != (want.command == nil) {
			t.Errorf("%s: its setup was asked for kind %q with the command %q, want opencode with %q", want.codename, got.kind, got.command, want.command)
		}
		// a command let start by its --server is said to the user, once; no other has anything said of its server
		said := 0
		for _, n := range c.notes[notes:] {
			if strings.Contains(n, "the server its command names") {
				said++
			}
		}
		if wantSaid := map[bool]int{true: 1}[want.codename == "served"]; said != wantSaid {
			t.Errorf("%s: %d notices of the server its command names, want %d (%q)", want.codename, said, wantSaid, c.notes[notes:])
		}
	}
}
