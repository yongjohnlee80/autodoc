//go:build !windows

package agents

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/procenv"
)

// TestACommandIsLeftAsWrittenUnderSh: /bin/sh finds a bare name as the OS finds a
// program, so an OpenCode's command there, and a Codex's, needs no binding: it runs as written and its setup is
// told the words as written, whatever else of that name stands on its PATH (a script of
// PowerShell's is nothing to /bin/sh).
func TestACommandIsLeftAsWrittenUnderSh(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"opencode.ps1", "opencode"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := procenv.Env{"PATH=" + dir}
	for _, kind := range []string{crew.KindOpenCode, crew.KindCodex} {
		for _, command := range [][]string{{"opencode", "--model", "x"}, {filepath.Join(dir, "opencode")}, {"opencode.ps1"}} {
			line, told, err := boundCommand(env, env, dir, command[0]+" --model x", kind, command)
			if err != nil || line != "" || !slices.Equal(told, command) {
				t.Errorf("%s, %q: line %q, told %q, %v; want it left as written", kind, command, line, told, err)
			}
		}
	}
}
