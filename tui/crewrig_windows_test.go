//go:build windows

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/tui/agents"
)

// rigCLIs puts stand-ins for OpenCode and Codex on the rig's PATH. Under PowerShell the window finds
// the program of either there before its setup is asked anything (agents' boundCommand), and a rig
// with none would have every such start refused, as a machine without the CLI has. A
// stand-in is a batch file that is never run: the rig's setup is its own, and its tabs' processes
// are fakes.
func rigCLIs(t *testing.T, s *seams) {
	t.Helper()
	bin := t.TempDir()
	for _, name := range []string{"opencode.cmd", "codex.cmd"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("@exit /b 0\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s.env = s.env.With("PATH=" + bin + string(os.PathListSeparator) + s.env.Get("PATH"))
}

// toldProgram is what the window tells a setup for an OpenCode's or a Codex's command whose program is the bare
// name: under PowerShell, the path of the file the line is bound to, which is what the terminal
// starts (the rig's stand-in, rigCLIs).
func toldProgram(a *agents.Agents, name string) string {
	path, err := procenv.LookPath(seamsOf(a).Env(), name)
	if err != nil {
		return name
	}
	return path
}

// sameProgram is whether two words name one program file: Windows' names are case-blind, and the
// extension of a file found on PATH is written as PATHEXT writes it.
func sameProgram(got, want string) bool { return strings.EqualFold(got, want) }
