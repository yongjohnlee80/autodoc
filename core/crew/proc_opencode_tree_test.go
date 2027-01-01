package crew_test

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

func init() { helperMains = append(helperMains, openCodeTreeStep) }

// openCodeTree names, in a process of TestUnderSharedOpenCodeAsksTheNearestOne's tree, the commands
// still to start, each the next one's parent: "|" between them, a space between their words.
const openCodeTree = "CREW_OPENCODE_TREE"

// openCodeTreeStep is one process of that tree, when this is one: it starts the next and waits for
// it, or, the last, answers what it runs under.
func openCodeTreeStep() bool {
	rest, ok := os.LookupEnv(openCodeTree)
	if !ok {
		return false
	}
	if rest == "." {
		shared, err := crew.UnderSharedOpenCode()
		switch {
		case err != nil:
			_, _ = os.Stdout.WriteString("answer: can't tell: " + err.Error() + "\n")
		case shared:
			_, _ = os.Stdout.WriteString("answer: shared\n")
		default:
			_, _ = os.Stdout.WriteString("answer: not shared\n")
		}
		return true
	}
	next, after, more := strings.Cut(rest, "|")
	if !more {
		after = "."
	}
	argv := strings.Split(next, " ")
	cmd := exec.Command(filepath.Join(os.Getenv("CREW_OPENCODE_DIR"), argv[0]), argv[1:]...)
	cmd.Env = append(os.Environ(), openCodeTree+"="+after)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	_ = cmd.Run()
	return true
}

// TestUnderSharedOpenCodeAsksTheNearestOne: this test's own program, copied under OpenCode's name and
// another's, run with OpenCode 2.5.1's words as the processes above.
func TestUnderSharedOpenCodeAsksTheNearestOne(t *testing.T) {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"opencode", "wrapper", "asks"} {
		to := filepath.Join(dir, name+ext)
		if runtime.GOOS == "windows" || os.Link(self, to) != nil { // a link to a program that runs can't be deleted on Windows
			copyProgram(t, self, to)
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
		argv := strings.Split(first, " ")
		cmd := exec.Command(filepath.Join(dir, argv[0]+ext), argv[1:]...)
		if ext != "" {
			rest = strings.ReplaceAll(strings.ReplaceAll("|"+rest, "|opencode ", "|opencode.exe "), "|wrapper ", "|wrapper.exe ")[1:]
			rest = strings.TrimSuffix(rest, "asks") + "asks.exe"
		}
		cmd.Env = append(os.Environ(), openCodeTree+"="+rest, "CREW_OPENCODE_DIR="+dir)
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "answer: "+c.want+"\n") {
			t.Errorf("under %s: %v, want %q:\n%s", c.tree, err, c.want, out)
		}
	}
}

// copyProgram copies the program from to to, where a link won't do.
func copyProgram(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}
