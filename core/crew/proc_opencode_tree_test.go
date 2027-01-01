//go:build linux || darwin

package crew_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// openCodeTree names, in a process of TestUnderSharedOpenCodeAsksTheNearestOne's tree, the commands
// still to start, each the next one's parent: "|" between them, a space between their words.
const openCodeTree = "CREW_OPENCODE_TREE"

// before TestMain, whose stand-in for the OpenCode CLI answers under that name
func init() {
	if rest, ok := os.LookupEnv(openCodeTree); ok {
		openCodeTreeStep(rest)
		os.Exit(0)
	}
}

// openCodeTreeStep is one process of that tree: it starts the next and waits for it, or, the last,
// answers what it runs under.
func openCodeTreeStep(rest string) {
	if rest == "" {
		shared, err := crew.UnderSharedOpenCode()
		switch {
		case err != nil:
			_, _ = os.Stdout.WriteString("answer: can't tell: " + err.Error() + "\n")
		case shared:
			_, _ = os.Stdout.WriteString("answer: shared\n")
		default:
			_, _ = os.Stdout.WriteString("answer: not shared\n")
		}
		return
	}
	next, after, _ := strings.Cut(rest, "|")
	if err := openCodeTreeCommand(os.Getenv("CREW_OPENCODE_DIR"), next, after).Run(); err != nil {
		_, _ = os.Stdout.WriteString(next + ": " + err.Error() + "\n")
	}
}

// openCodeTreeCommand is the process for command, a program of dir and its words, that starts rest.
func openCodeTreeCommand(dir, command, rest string) *exec.Cmd {
	argv := strings.Split(command, " ")
	cmd := exec.Command(filepath.Join(dir, argv[0]), argv[1:]...)
	cmd.Env = append(os.Environ(), openCodeTree+"="+rest, "CREW_OPENCODE_DIR="+dir)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd
}

// TestUnderSharedOpenCodeAsksTheNearestOne: this test's own program, under OpenCode's name and
// another's, run with OpenCode 2.5.1's words as the processes above. Windows's is internal/proctree's,
// which reads them there.
func TestUnderSharedOpenCodeAsksTheNearestOne(t *testing.T) {
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"opencode", "wrapper", "asks"} {
		if to := filepath.Join(dir, name); os.Link(self, to) != nil {
			if err := copyTo(self, to); err != nil {
				t.Fatal(err)
			}
		}
	}
	const (
		shared  = "opencode serve --service"
		private = "opencode serve --stdio --port 0"
	)
	for _, c := range []struct{ tree, want string }{
		{shared, "shared"},
		{shared + "|wrapper serve --stdio", "shared"}, // another program between them
		{private, "not shared"},
		{shared + "|opencode --standalone|" + private, "not shared"}, // a private one under the shared one
		{"wrapper serve --service", "not shared"},                    // no OpenCode above
	} {
		first, rest, _ := strings.Cut(c.tree+"|asks", "|")
		cmd := openCodeTreeCommand(dir, first, rest)
		cmd.Stdout, cmd.Stderr = nil, nil
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != "answer: "+c.want+"\n" {
			t.Errorf("under %s: %v, want %q:\n%s", c.tree, err, c.want, out)
		}
	}
}
