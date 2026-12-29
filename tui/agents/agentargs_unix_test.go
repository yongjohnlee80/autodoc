//go:build linux || darwin

package agents

import (
	"testing"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
)

// agentCommandCases on Unix: /bin/sh, the CLI by its quoted path.
func agentCommandCases(t *testing.T) []agentCommandCase {
	cli := printingCLI(t, "o'brien dir", "agent")
	return []agentCommandCase{{label: "sh", env: procenv.Env(nil), call: ShellQuote(cli)}}
}

// flagLines on Unix, as /bin/sh reads a line.
func flagLines() []flagLine {
	return []flagLine{
		{"", []string{}},
		{" --model x", []string{"--model", "x"}},
		{" --prompt 'a # b' \"c ; d > e\" f\\ g", []string{"--prompt", "a # b", "c ; d > e", "f g"}},
		{" a#b --note=x#y", []string{"a#b", "--note=x#y"}},
		{" \\\n--model x", []string{"--model", "x"}},
		{" --mo\\\ndel x", []string{"--model", "x"}},
		{" --model x \\\n", []string{"--model", "x"}},
		{" --model x\\\n# joined to the word before it", []string{"--model", "x#", "joined", "to", "the", "word", "before", "it"}},
		{" --% '--%'", []string{"--%", "--%"}}, // PowerShell's token is a word like any other here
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
	}
}

// markerLines on Unix: none (PowerShell's stop-parsing token means nothing to /bin/sh).
func markerLines() []string { return nil }
