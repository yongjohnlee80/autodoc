//go:build windows

package agents

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/internal/usershell"
)

// TestTheWindowBindsOnlyAnOpenCodesToldCommandUnderPowerShell: under PowerShell the window binds
// an OpenCode's command, and no other. On a PATH whose first folder holds a script of the name
// alone (PowerShell's own choice) and whose second holds the program:
//
//   - an OpenCode told its command is refused, naming the script and saying what to write;
//   - with the program's folder first, its line names the program by its path, and its setup is
//     told that path and the command's other words;
//   - another kind's command, and an OpenCode's that the setup is told no words of, run as
//     written: nothing asks their program anything their start depends on.
func TestTheWindowBindsOnlyAnOpenCodesToldCommandUnderPowerShell(t *testing.T) {
	root := t.TempDir()
	put := func(folder, name string) string {
		t.Helper()
		dir := filepath.Join(root, folder)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("@exit /b 0\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	script := put("script", "opencode.ps1")
	put("script", "claude.ps1")
	program := put("npm", "opencode.cmd")
	put("npm", "claude.cmd")
	sys32 := filepath.Join(os.Getenv("SystemRoot"), "System32")
	shellEnv := procenv.Env(nil).With("PATH=" + filepath.Join(sys32, "WindowsPowerShell", "v1.0") + ";" + sys32)
	scriptFirst := []string{"PATH=" + filepath.Dir(script) + ";" + filepath.Dir(program), "PATHEXT=.COM;.EXE;.BAT;.CMD"}
	programFirst := []string{"PATH=" + filepath.Dir(program) + ";" + filepath.Dir(script), "PATHEXT=.COM;.EXE;.BAT;.CMD"}

	_, _, err := boundCommand(shellEnv, scriptFirst, root, "opencode --model x", crew.KindOpenCode, []string{"opencode", "--model", "x"})
	if !errors.Is(err, usershell.ErrScript) || !strings.Contains(err.Error(), script) || !strings.Contains(err.Error(), "full path") {
		t.Errorf("an OpenCode whose PATH holds the script alone first: %v; want it refused, naming %s and saying to name the program by its full path", err, script)
	}
	line, told, err := boundCommand(shellEnv, programFirst, root, "opencode --model x", crew.KindOpenCode, []string{"opencode", "--model", "x"})
	if want := "& " + usershell.Commands(shellEnv).Quote(program) + " --model x"; err != nil || line != want || !slices.Equal(told, []string{program, "--model", "x"}) {
		t.Errorf("an OpenCode whose PATH holds the program first: line %q, told %q, %v; want %q and the program's path told", line, told, err, want)
	}
	// later entries of an environment win, as for the process: the agent's PATH over the window's
	line, told, err = boundCommand(shellEnv, slices.Concat(scriptFirst, programFirst), root, "opencode", crew.KindOpenCode, []string{"opencode"})
	if err != nil || !slices.Equal(told, []string{program}) || line == "" {
		t.Errorf("an environment that sets PATH twice: line %q, told %q, %v; want the later PATH's program", line, told, err)
	}
	for name, c := range map[string]struct {
		kind, filled string
		command      []string
	}{
		"another kind, told its command": {crew.KindClaude, "claude --model x", []string{"claude", "--model", "x"}},
		"an OpenCode told no words":      {crew.KindOpenCode, "opencode --model $m", nil},
	} {
		line, told, err := boundCommand(shellEnv, scriptFirst, root, c.filled, c.kind, c.command)
		if err != nil || line != "" || !slices.Equal(told, c.command) {
			t.Errorf("%s: line %q, told %q, %v; want the command as written and its setup told %q", name, line, told, err, c.command)
		}
	}
}
