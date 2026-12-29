//go:build windows

package usershell

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
)

// TestAPowerShellLineIsBoundAsWindowsNamesFiles: what Bind does that only Windows' names show. A
// name's extension is matched in any case, and the file found is named as it was written; a path
// from a drive's root or from a drive's own current folder names no one file where the line is
// read, and is refused.
func TestAPowerShellLineIsBoundAsWindowsNamesFiles(t *testing.T) {
	root := bindTree(t, map[string][]string{"npm": {"opencode.cmd", "opencode.ps1"}, "script": {"opencode.ps1"}})
	npm := filepath.Join(root, "npm")
	env := procenv.Env{"PATH=" + filepath.Join(root, "script") + ";" + npm}
	for _, k := range []kind{powershell, winps} {
		s := Shell{Program: "powershell", kind: k}
		bound, program, err := s.Bind("opencode.CMD -c", env, root)
		if want := filepath.Join(npm, "opencode.CMD"); err != nil || program != want || bound != "& "+quotePowerShell(want)+" -c" {
			t.Errorf("opencode.CMD: bound to %q (program %q), %v; want the file of that name, as written: %q", bound, program, err, want)
		}
		if _, _, err := s.Bind("OPENCODE.PS1", env, root); !errors.Is(err, ErrScript) {
			t.Errorf("OPENCODE.PS1: %v; want it refused as a script", err)
		}
		for _, line := range []string{`\tools\opencode`, `\tools\opencode.cmd x`, `C:opencode`, `C:tools\opencode.exe`, `/tools/opencode`} {
			if !psPlain(line) {
				t.Fatalf("the line %q is not one of PowerShell's plain ones, so it shows nothing here", line)
			}
			if bound, program, err := s.Bind(line, env, root); !errors.Is(err, ErrPartPath) || bound != "" || program != "" {
				t.Errorf("%q: bound to %q (program %q), %v; want it refused: its path names no one file here", line, bound, program, err)
			}
		}
	}
}
