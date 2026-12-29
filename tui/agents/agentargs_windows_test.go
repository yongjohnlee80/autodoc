//go:build windows

package agents

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/internal/usershell"
)

// agentCommandCases on Windows: Windows PowerShell 5.1 (a PATH without pwsh) and pwsh where the
// runner has it, each calling the CLI two ways: an .exe by its quoted path, and a batch file (npm's
// .cmd shim, which runs the .exe through %*) by its bare name, found through PATHEXT.
func agentCommandCases(t *testing.T) []agentCommandCase {
	exe := printingCLI(t, "o'brien dir", "agent.exe")
	shimDir := filepath.Join(t.TempDir(), "o'brien shim")
	if err := os.MkdirAll(shimDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shimDir, "agentcli.cmd"), []byte("@\""+exe+"\" %*\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	sys32 := filepath.Join(os.Getenv("SystemRoot"), "System32")
	shells := []struct {
		label string
		path  string
	}{{"winps", filepath.Join(sys32, "WindowsPowerShell", "v1.0")}}
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		shells = append(shells, struct {
			label string
			path  string
		}{"pwsh", filepath.Dir(pwsh)})
	}
	var cases []agentCommandCase
	for _, s := range shells {
		env := procenv.Env(nil).With("PATH="+shimDir+";"+s.path+";"+sys32, "PATHEXT=.COM;.EXE;.BAT;.CMD")
		sh := usershell.Commands(env)
		cases = append(cases,
			agentCommandCase{label: s.label + " exe", env: env, call: "& " + sh.Quote(exe)},
			agentCommandCase{label: s.label + " cmd shim", env: env, call: "agentcli"})
	}
	return cases
}

// flagLines on Windows, as PowerShell reads a line (Windows PowerShell 5.1 and pwsh alike). A line
// is told only when it is written in PowerShell's few plain characters (usershell's psPlain), and
// the told ones are run: each shape psPlain lets through reaches the CLI as it was read, by an
// .exe and by a batch file, in both PowerShells.
func flagLines() []flagLine {
	return []flagLine{
		{"", []string{}},
		{" --model x", []string{"--model", "x"}},
		{" --dir 'a b' --note='c d' \"e f\"", []string{"--dir", "a b", "--note=c d", "e f"}},
		{" 'a,b' \"c,d\" 'o''brien' \"it's (x)\"", []string{"a,b", "c,d", "o'brien", "it's (x)"}},
		{" C:\\x\\ 'C:\\y\\' -c --a.b=c:d", []string{`C:\x\`, `C:\y\`, "-c", "--a.b=c:d"}},
		{" '-a.b' x~1 '~/y' a/b-4.5", []string{"-a.b", "x~1", "~/y", "a/b-4.5"}},
		{" 'a(b)' \"(c)\" 'd)e' ''''", []string{"a(b)", "(c)", "d)e", "'"}}, // no space in them: handed on with no quote around them
		{" --prompt 'a # b' a#b", nil}, // a # is none of the plain characters, quoted or not
		{" `\n--model x", nil},         // nor is an escape: a continuation is not followed
		{" `\r# note", nil},            // an escape at a word's start is passed over, and the # begins a comment
		{" ` # note", nil},
		{" `\t# note", nil},
		{" --model ''", nil}, // an empty word: 5.1 hands a program none
		{" --model \"\"", nil},
		{" 'a b\\'", nil},   // a space and a last backslash: 5.1 takes the words after it into this one
		{" -a.b", nil},      // a parameter to PowerShell, whose name ends at the .
		{" -x:", nil},       // and which takes the word after a last :
		{" 'a'b", nil},      // a quote that does not close its word
		{" ~/x", nil},       // pwsh may put the home folder there
		{" Jos\u00e9", nil}, // any character past ASCII
		{" --% --model x", nil},
		{" --model x --%", nil},
		{" '--%' x", nil},
		{" \"--%\" x", nil},
		{" --'%' x", nil},
		{"\u00a0--model x", nil},     // a no-break space is a blank to PowerShell
		{" \u2018a b\u2019", nil},    // and a typographic quote a quote
		{"\u2028--model x", nil},     // a line separator is a blank too
		{" --%\u2028--model x", nil}, // the token, ended by a line separator
		{" --%\u2029--model x", nil}, // and by a paragraph separator
		{" a,b", nil},                // a comma outside quotes: a list to a command of PowerShell's own
		{" \"a`nb\"", nil},           // an escape that makes another character
		{" x\rexit", nil},            // a carriage return alone is a new line
		{" --model $model", nil},
		{" @more", nil},
		{" --model 'left open", nil},
		{" --model x `", nil},
		{" --model x `\n# a comment after a continuation", nil},
		{" --model x # a comment", nil},
		{" > out", nil},
		{" ; exit", nil},
		{" | Out-Null", nil},
	}
}

// markerLines on Windows: lines that are never told, run for the record with a flag written after
// them (never run so by AutoDoc): the stop-parsing token in each spelling, an escape before a
// comment, a word with a space and a last backslash.
func markerLines() []string {
	return []string{" --% --model x", " '--%' x", " \"--%\" x", " --'%' x", "\u00a0--model x", " --%\u2028--model x", " --%\u2029--model x",
		" ` # note", " `\r# note", " 'a b\\'"}
}

// Two of the reasons psPlain gives for a line it does not let through, held here against what
// each PowerShell really hands a program (never run so by AutoDoc: neither line is told).
//
// A comma inside a word, outside quotes: a native program, an .exe or a batch file, is given the
// word as written. It is not told all the same: the same name may be a script or a function of
// PowerShell's own (an agent CLI's .ps1 shim), which is given a list, and which of the two a name
// is, is not known where the line is read. In quotes ('a,b') it is one word to either, and told.
//
// An empty word: Windows PowerShell 5.1 hands a program no word for it, so the word before it
// takes the next one, here the flag; pwsh, passing arguments its Standard way (usershell's Run),
// hands it on.
func TestWhatAProgramIsGivenForAWordPowerShellMayChange(t *testing.T) {
	const flag = "--standalone"
	for _, c := range agentCommandCases(t) {
		got, err := flagGiven(c, c.call+" a,b", flag)
		if want := []string{"a,b", flag}; err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: after … a,b the CLI was given %q (%v), want %q: the word as written", c.label, got, err, want)
		}
		want := []string{"--model", "", flag}
		if strings.HasPrefix(c.label, "winps") {
			want = []string{"--model", flag} // the empty word is gone, and --model takes the flag
		}
		got, err = flagGiven(c, c.call+" --model ''", flag)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: after … --model '' the CLI was given %q (%v), want %q", c.label, got, err, want)
		}
	}
}
