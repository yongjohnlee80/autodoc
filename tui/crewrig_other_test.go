//go:build !windows

package tui

import (
	"testing"

	"github.com/yongjohnlee80/autodoc/tui/agents"
)

// rigCLIs does nothing here: /bin/sh finds a program as the OS does, so the window looks no
// agent CLI up before its setup is asked (on Windows, under PowerShell, it does: see the Windows
// file).
func rigCLIs(*testing.T, *seams) {}

// toldProgram is what the window tells a setup for a command whose program is the bare name: the
// name, as written.
func toldProgram(_ *agents.Agents, name string) string { return name }

// sameProgram is whether two words name one program: the same word.
func sameProgram(got, want string) bool { return got == want }
