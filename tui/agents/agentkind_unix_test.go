//go:build linux || darwin

package agents

import (
	"slices"
	"testing"
)

// On Unix a profile's command is read as /bin/sh reads it: a path with a backslash-escaped space and
// a quoted argument is that program, and its kind its name.
func TestAPathInAProfilesCommandIsItsProgramOnUnix(t *testing.T) {
	cmd := `/opt/a\ b/claude --model "haiku 4"`
	if got := agentProgram(cmd); got != "/opt/a b/claude" {
		t.Errorf("agentProgram(%q) = %q, want the path", cmd, got)
	}
	if got := agentKind(cmd); got != "claude" {
		t.Errorf("agentKind(%q) = %q, want claude", cmd, got)
	}
}

// TestAgentKindReadsTheShellsWords: an agent's kind is the program its command runs, its words read
// as /bin/sh reads them (as they always were on Unix), past assignments and the wrappers named; an unknown wrapper is its kind.
func TestAgentKindReadsTheShellsWords(t *testing.T) {
	for command, want := range map[string]string{
		"claude --model haiku":                   "claude",
		"NOTE='two words' claude --model haiku":  "claude",
		`A=1 B="x y" /usr/local/bin/codex`:       "codex",
		`'/opt/my tools/claude' --resume`:        "claude",
		`"cla"ude`:                               "claude",
		`claude\ code`:                           "claude code",
		"env -i HOME=/tmp claude":                "claude",
		"env -u FOO -C /tmp NOTE='a b' codex":    "codex",
		"/usr/bin/env -- codex":                  "codex",
		"env -S 'X=1 claude --model haiku'":      "claude",
		"exec -a name claude":                    "claude",
		"nohup codex":                            "codex",
		"command -- claude":                      "claude",
		"mise exec node@22 -- codex --full-auto": "codex",
		"mise x -- claude":                       "claude",
		"mise exec node@22":                      "mise",
		"'NOTE=x' claude":                        "NOTE=x", // a quoted NAME is no assignment: the shell runs it
		"firejail claude":                        "firejail",
		"":                                       "agent",
		"A=1":                                    "agent",
	} {
		if got := agentKind(command); got != want {
			t.Errorf("agentKind(%q) = %q, want %q", command, got, want)
		}
	}
}

// TestASetupIsToldTheWordsOfAKindsOwnCommand: a crew start's setup is told the command's words from
// its program on, as /bin/sh reads them and past the wrappers agentKind reads past, when that
// program is the kind's own CLI: so an OpenCode's own --standalone or --server is seen before the
// setup adds a flag OpenCode refuses twice. A profile set to a kind whose command runs a wrapper of
// another name, or mise's own default program, tells none: the wrapper's words say nothing of what
// the CLI is given, and the setup would run the wrapper to read it.
func TestASetupIsToldTheWordsOfAKindsOwnCommand(t *testing.T) {
	for _, c := range []struct {
		kind, command string
		want          []string
	}{
		{"", "opencode", []string{"opencode"}},
		{"", "opencode --model 'a b' --standalone", []string{"opencode", "--model", "a b", "--standalone"}},
		{"", `NOTE='two words' /opt/oc/opencode --server "http://127.0.0.1:4096"`, []string{"/opt/oc/opencode", "--server", "http://127.0.0.1:4096"}},
		{"", "env -i HOME=/tmp opencode --model x", []string{"opencode", "--model", "x"}},
		{"", "mise exec node@22 -- opencode --model x", []string{"opencode", "--model", "x"}},
		{"opencode", "opencode --model x", []string{"opencode", "--model", "x"}},
		{"opencode", "wrapped --model x", nil},
		{"opencode", "mise exec opencode@2", nil},
		{"codex", "opencode --model x", nil},
		{"", "", nil},
	} {
		p := AgentProfile{Name: "one", Command: c.command, Kind: c.kind}
		if got := p.setupCommand(); !slices.Equal(got, c.want) || (got == nil) != (c.want == nil) {
			t.Errorf("kind %q, command %q: the setup is told %q, want %q", c.kind, c.command, got, c.want)
		}
	}
	// the words are the program's and those after it: agentProgram is the first of them
	if got := agentCommandWords("A=1 exec -a name claude --resume"); !slices.Equal(got, []string{"claude", "--resume"}) {
		t.Errorf("agentCommandWords: %q, want the program and its argument", got)
	}
}
