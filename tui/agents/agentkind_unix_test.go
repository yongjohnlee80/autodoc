//go:build linux || darwin

package agents

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/tui/feature"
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

// TestASetupIsToldTheWordsOfAKindsOwnCommand: a crew start's setup is told the words of the agent's
// command when the line is one simple command whose program, as written, is the kind's own CLI:
// then the CLI a probe finds is the one the shell runs, and a flag added at the line's end is its
// own. Any other line tells none: a variable or a launcher first can make the shell run another
// CLI, a wrapper's words say nothing of what the CLI is given, and after a second command the
// line's end is not the CLI's. An OpenCode's such line is refused unless it says --standalone or
// --server itself behind nothing but variables, env or mise exec (crew.UnreadCommand); another
// kind's is never refused here.
func TestASetupIsToldTheWordsOfAKindsOwnCommand(t *testing.T) {
	for _, c := range []struct {
		kind, command string
		want          []string
		refused       bool
	}{
		{"", "opencode", []string{"opencode"}, false},
		{"", "opencode --model 'a b' --standalone", []string{"opencode", "--model", "a b", "--standalone"}, false},
		{"", "/opt/oc/opencode --model x", []string{"/opt/oc/opencode", "--model", "x"}, false},
		{"opencode", "opencode --model x", []string{"opencode", "--model", "x"}, false},
		// operators inside quotes are the word's own
		{"", "opencode --prompt 'a && b; c | d > e'", []string{"opencode", "--prompt", "a && b; c | d > e"}, false},
		// a word the shell expands may reach the CLI as none or as several: the line is not its
		// words as written (`--model $MODEL`, unset, leaves --model to take the flag for its value)
		{"", "opencode --model $MODEL", nil, true},
		{"", `opencode --model "$MODEL" --standalone`, nil, true},
		{"", "opencode `cat args`", nil, true},
		{"", "opencode --prompt *", nil, true},
		{"", "FOO=1 opencode $EXTRA --standalone", nil, true},
		{"", "env FOO=$BAR opencode --standalone", nil, true}, // env's words are argv: an expansion can add words
		// what is single-quoted or escaped is as written
		{"", `opencode --prompt 'costs $5 * 2' --model a\$b`, []string{"opencode", "--prompt", "costs $5 * 2", "--model", "a$b"}, false},
		// the shell's own variables take what it expands as a value, never as a word
		{"", "PATH=/opt/oc2/bin:$PATH opencode --model x --standalone", nil, false},
		{"", `NOTE="$USER at $(hostname)" opencode --standalone`, nil, false},
		{"", "NOTE=$(host name) opencode --standalone", nil, false}, // a substitution is part of the variable's word, blanks and all
		{"", "NOTE=$(host name) opencode", nil, true},               // and the program after it is still read: no flag, refused
		{"", "opencode --model $(cat model)", nil, true},
		{"", "KEY=$(pass show key) claude --resume", nil, false},
		// a line continuation is gone before the line is read: between words and inside one it is
		// nothing, and a # after one is still a comment's, which would hold the setup's flag
		{"", "opencode \\\n--model x", []string{"opencode", "--model", "x"}, false},
		{"", "open\\\ncode --mo\\\ndel x \\\n", []string{"opencode", "--model", "x"}, false},
		{"", "opencode --model x \\\n# the flag would be in here", nil, true},
		{"", "opencode --model x \\\n\\\n  # and here", nil, true},
		// a line that ends on an escape or inside a quote would take the setup's flag into its last word
		{"", `opencode --model x \`, nil, true},
		{"", `opencode --prompt 'left open`, nil, true},
		{"", `FOO=1 opencode --standalone "left open`, nil, true},
		// a redirection: what follows it is a file's name, and the line is not the CLI's words alone
		{"", "opencode 2>&1", nil, true},
		{"", "opencode --standalone 2>&1", nil, true},
		{"", "opencode > --standalone", nil, true},
		{"", "opencode>log", nil, true},
		// a variable or a launcher before the program: none told, and refused without the flag
		{"", `NOTE='two words' /opt/oc/opencode --server "http://127.0.0.1:4096"`, nil, false},
		{"", "PATH=/opt/oc2/bin:$PATH opencode --model x", nil, true},
		{"", "env -i HOME=/tmp opencode --model x", nil, true},
		{"", "mise exec node@22 -- opencode --model x", nil, true},
		{"", "mise exec opencode@2.5.1 -- opencode --standalone", nil, false},
		// a wrapper of another name
		{"opencode", "wrapped --model x", nil, true},
		{"", "env FOO=1 opencode --standalone", nil, false},
		{"", "FOO=1 BAR=2 opencode --model x --standalone", nil, false},
		{"", "env -i opencode --standalone", nil, true}, // an option of env's own: what it hands on is not read
		// a wrapper of another name, a shell, another launcher: refused whatever they say
		{"opencode", "wrapped --standalone=true", nil, true},
		{"opencode", "wrapped -- --standalone", nil, true},
		{"opencode", "wrapped --standalone opencode", nil, true},
		{"opencode", "bash -c opencode --standalone", nil, true}, // the flag is the shell's own word
		{"opencode", "bash -lc 'opencode --standalone'", nil, true},
		{"opencode", "nice opencode --standalone", nil, true},
		{"", "env -i HOME=/tmp opencode -- --standalone", nil, true}, // after OpenCode's own -- it is no option
		{"opencode", "mise exec opencode@2", nil, true},
		{"opencode", "OC=/opt/oc/opencode wrapped --model x", nil, true}, // a variable whose value names the CLI is no program
		// more than one command: the line's end is not the CLI's
		{"", "opencode && echo done", nil, true},
		{"", "opencode --standalone && echo done", nil, true},
		{"", "opencode && echo --standalone", nil, true},
		{"opencode", "echo opencode --standalone && exec opencode", nil, true}, // the first command's words are not the OpenCode's that runs
		{"", "opencode; echo done", nil, true},
		{"", "opencode | tee log", nil, true},
		{"", "opencode &", nil, true},
		{"", "opencode # --standalone", nil, true},
		// another kind reads no word of its command: none told for such a line, and never refused
		{"codex", "opencode --model x", nil, false},
		{"", "env FOO=1 claude --resume", nil, false},
		{"", "claude && echo done", nil, false},
		{"", "claude --resume", []string{"claude", "--resume"}, false},
		{"", "claude --model $CLAUDE_MODEL", nil, false},
		{"", "", nil, false},
	} {
		p := AgentProfile{Name: "one", Command: c.command, Kind: c.kind}
		got, _, err := p.setupCommand(c.command)
		if !slices.Equal(got, c.want) || (got == nil) != (c.want == nil) || (err != nil) != c.refused {
			t.Errorf("kind %q, command %q: the setup is told %q, refused %v (%v); want %q, refused %v", c.kind, c.command, got, err != nil, err, c.want, c.refused)
		}
		if err != nil && (!strings.Contains(err.Error(), "--standalone") || strings.Contains(err.Error(), "HOME=/tmp") || strings.Contains(err.Error(), "/opt/oc2")) {
			t.Errorf("kind %q, command %q: the refusal %q; want it to name --standalone and no word of the command", c.kind, c.command, err)
		}
	}
	// a kind is read from the first simple command alone: `opencode;` is opencode, and what follows
	// the ; is another command's
	for _, line := range []string{"opencode; echo done", "opencode>log", "opencode|tee log", "NOTE=$(host name) opencode", "NOTE=`host name` opencode --model x"} {
		if got := agentKind(line); got != "opencode" {
			t.Errorf("agentKind(%q) = %q, want opencode", line, got)
		}
	}
	// a variable set from a command, as a key often is, hides no program after it
	if got := agentKind("KEY=$(pass show key) claude --resume"); got != "claude" {
		t.Errorf("agentKind: %q, want claude", got)
	}
	// the words are the program's and those after it: agentProgram is the first of them
	if got := agentCommandWords("A=1 exec -a name claude --resume"); !slices.Equal(got, []string{"claude", "--resume"}) {
		t.Errorf("agentCommandWords: %q, want the program and its argument", got)
	}
}

// A command that names its server behind a variable or a launcher starts, and the window is given
// what to tell the user of it, as the setup tells it of a command it was told. One with a server
// of its own, and one the setup is told, give the window nothing to say.
func TestTheWindowIsToldWhatToSayOfACommandThatNamesItsServer(t *testing.T) {
	for command, said := range map[string]bool{
		"FOO=1 opencode --server http://127.0.0.1:4096":               true,
		"env FOO=1 opencode --model x --server=http://127.0.0.1:4096": true,
		"mise exec opencode@2 -- opencode --server http://h:4096":     true,
		"FOO=1 opencode --standalone":                                 false,
		"opencode --server http://127.0.0.1:4096":                     false, // told to the setup, which says it itself
		"opencode --model x":                                          false,
	} {
		p := AgentProfile{Name: "one", Command: command}
		_, notices, err := p.setupCommand(command)
		if err != nil {
			t.Errorf("%q: %v; want it started", command, err)
			continue
		}
		if said && (len(notices) != 1 || !strings.Contains(notices[0], "the server its command names") || !strings.Contains(notices[0], "as another agent")) {
			t.Errorf("%q: the window is told %q; want one notice of the server its command names", command, notices)
		}
		if !said && len(notices) != 0 {
			t.Errorf("%q: the window is told %q, want nothing", command, notices)
		}
	}
}

// What the setup is told is read from the command the terminal runs, with the workspace's values
// filled in and quoted, not from the profile's own: a {root} there is a pattern to a shell, and a
// root with a blank or a quote in it is still one word once filled.
func TestTheSetupIsToldTheCommandTheTerminalRuns(t *testing.T) {
	env := procenv.Env(nil)
	ws := feature.Workspace{ID: 1, Name: `say "hi" now it's`, Root: filepath.Join(t.TempDir(), "it's a root")}
	p := AgentProfile{Name: "one", Command: "opencode --model x {root} {workspace}"}
	filled, err := fillAgentCommand(env, p.Command, ws)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := p.setupCommand(filled)
	if want := []string{"opencode", "--model", "x", ws.Root, ws.Name}; err != nil || !slices.Equal(got, want) {
		t.Errorf("the filled command %q: the setup is told %q, %v; want %q", filled, got, err, want)
	}
	if got, _, err := p.setupCommand(p.Command); err == nil || got != nil {
		t.Errorf("the profile's own command, not filled: told %q, %v; want it refused (its {root} is no word as written)", got, err)
	}
}

// A flag written after a line the window tells its setup reaches the line's program as an argument
// of its own, through the shell that runs the line: whatever the classifier lets through, the
// shell must hand on. The CLI is this test binary under the name opencode, printing what it was
// given. A line the flag would not reach (a comment after a continuation, an escape or a quote
// left open, a redirection, an expansion, a second command) is not told, and so is never given
// one: for an OpenCode it is refused.
func TestAFlagWrittenAfterALineTheWindowTellsReachesItsProgram(t *testing.T) {
	env := procenv.Env(nil)
	call := ShellQuote(printingCLI(t, "a dir", "opencode"))
	const flag = "--standalone"
	for _, c := range []struct {
		tail string   // what follows the CLI on the line
		want []string // the CLI's own arguments when the line is told; nil when it must not be
	}{
		{"", []string{}},
		{" --model x", []string{"--model", "x"}},
		{" --prompt 'a # b' \"c ; d > e\" f\\ g", []string{"--prompt", "a # b", "c ; d > e", "f g"}},
		{" a#b --note=x#y", []string{"a#b", "--note=x#y"}},
		{" \\\n--model x", []string{"--model", "x"}},
		{" --mo\\\ndel x", []string{"--model", "x"}},
		{" --model x \\\n", []string{"--model", "x"}},
		{" --model x\\\n# joined to the word before it", []string{"--model", "x#", "joined", "to", "the", "word", "before", "it"}},
		{" --model x \\\n# a comment after a continuation", nil},
		{" --model x # a comment", nil},
		{" --model x \\", nil},
		{" --model 'left open", nil},
		{" --model \"left open", nil},
		{" > out", nil},
		{" --model $MODEL", nil},
		{" `true`", nil},
		{" $(true)", nil},
		{" *", nil},
		{" ; true", nil},
		{" && true", nil},
		{" | cat", nil},
	} {
		line := call + c.tail
		p := AgentProfile{Name: "one", Command: line}
		words, _, err := p.setupCommand(line)
		if c.want == nil {
			if words != nil || err == nil {
				t.Errorf("the line …%q: told %q, %v; want none told and the start refused: a flag after it would not reach the CLI", c.tail, words, err)
			}
			continue
		}
		if err != nil || len(words) != len(c.want)+1 || !slices.Equal(words[1:], c.want) {
			t.Errorf("the line …%q: told %q, %v; want the CLI and %q", c.tail, words, err, c.want)
			continue
		}
		prog, args := agentArgv(env, line)
		args, err = withCommandArgs(env, args, []string{flag})
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(prog, args...)
		cmd.Env = env.With(argvPrinterEnv + "=1")
		out, err := cmd.Output()
		if err != nil {
			t.Errorf("the line …%q: %s %q: %v (%s)", c.tail, prog, args, err, out)
			continue
		}
		var got []string
		if err := json.Unmarshal(out, &got); err != nil {
			t.Errorf("the line …%q printed %q", c.tail, out)
			continue
		}
		if want := append(slices.Clone(c.want), flag); !slices.Equal(got, want) {
			t.Errorf("the line …%q with the flag written after it: the CLI was given %q, want %q", c.tail, got, want)
		}
	}
}
