package agents

import (
	"encoding/json"
	"os/exec"
	"slices"
	"testing"
)

// A flag written after a line the window tells its setup reaches the line's program as an argument
// of its own, through the shell that runs the line, in every shell this OS has (agentCommandCases:
// /bin/sh; Windows PowerShell 5.1 and pwsh): whatever the reading of a line lets through, the
// shell must hand on. The CLI is this test binary, printing what it was given. A line the flag
// would not reach (flagLines: a comment after a continuation, an escape or a quote left open, a
// redirection, an expansion, a second command; for PowerShell, any line written in more than its
// few plain characters) is not told, and so is never given one.
func TestAFlagWrittenAfterALineReachesItsProgramInEveryShell(t *testing.T) {
	const flag = "--standalone"
	given := func(t *testing.T, c agentCommandCase, line string) ([]string, error) {
		t.Helper()
		return flagGiven(c, line, flag)
	}
	for _, c := range agentCommandCases(t) {
		t.Run(c.label, func(t *testing.T) {
			for _, l := range flagLines() {
				line := c.call + l.tail
				p := AgentProfile{Name: "one", Command: line}
				words, _, _ := p.setupCommand(line)
				if l.want == nil {
					if words != nil {
						t.Errorf("the line …%q: the setup is told %q; want none: a flag written after it would not reach the CLI", l.tail, words)
					}
					continue
				}
				if len(words) != len(l.want)+1 || !slices.Equal(words[1:], l.want) {
					t.Errorf("the line …%q: the setup is told %q; want the CLI and %q", l.tail, words, l.want)
					continue
				}
				got, err := given(t, c, line)
				if err != nil {
					t.Errorf("the line …%q with the flag written after it: %v", l.tail, err)
					continue
				}
				if want := append(slices.Clone(l.want), flag); !slices.Equal(got, want) {
					t.Errorf("the line …%q with the flag written after it: the CLI was given %q, want %q", l.tail, got, want)
				}
			}
			// for the record: what the CLI would be given after a line with the stop-parsing token,
			// which is why such a line is never told
			for _, tail := range markerLines() {
				got, err := given(t, c, c.call+tail)
				t.Logf("not told, and run here only to see: the line …%q with the flag written after it gives the CLI %q (%v)", tail, got, err)
			}
		})
	}
}

// flagGiven is what the CLI of c is given when line is run by c's shell with flag written after it
// as a setup's argument is (withCommandArgs): the CLI is this test binary, printing its arguments.
func flagGiven(c agentCommandCase, line, flag string) ([]string, error) {
	prog, args := agentArgv(c.env, line)
	args, err := withCommandArgs(c.env, args, []string{flag})
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(prog, args...)
	cmd.Env = c.env.With(argvPrinterEnv + "=1")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		return nil, err
	}
	return got, nil
}
