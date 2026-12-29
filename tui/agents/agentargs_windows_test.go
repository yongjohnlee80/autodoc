//go:build windows

package agents

import (
	"os"
	"os/exec"
	"path/filepath"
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

// flagLines on Windows, as PowerShell reads a line (Windows PowerShell 5.1 and pwsh alike).
func flagLines() []flagLine {
	return []flagLine{
		{"", []string{}},
		{" --model x", []string{"--model", "x"}},
		{" --prompt 'a # b' a#b", []string{"--prompt", "a # b", "a#b"}},
		{" `\n--model x", []string{"--model", "x"}},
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
		{" a,b", nil},                // a list reaches a program as several words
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

// markerLines on Windows: lines with the stop-parsing token in each spelling, run for the record
// with a flag written after them (never told, so never run so by AutoDoc).
func markerLines() []string {
	return []string{" --% --model x", " '--%' x", " \"--%\" x", " --'%' x", "\u00a0--model x", " --%\u2028--model x", " --%\u2029--model x"}
}
