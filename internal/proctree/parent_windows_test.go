//go:build windows

package proctree

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// underTree names, in a process of TestWhatAProcessRunsUnder's tree, the commands still to start, each
// the next one's parent: "|" between them, a space between their words.
const underTree = "PROCTREE_UNDER"

// a process of the tree has another program's words, which the test flags would not take
func init() {
	rest, ok := os.LookupEnv(underTree)
	if !ok {
		return
	}
	if rest == "" {
		crew.ProcParent, crew.ProcCommand = Parent, Command // as app sets them
		shared, err := crew.UnderSharedOpenCode()
		parent, name, parentErr := Parent(os.Getpid())
		argv, argvErr := Command(parent)
		fmt.Printf("shared %v, %v; %s, %v; under %q, %v\n", shared, err, name, parentErr, argv[min(1, len(argv)):], argvErr)
		os.Exit(0)
	}
	next, after, _ := strings.Cut(rest, "|")
	cmd := underCommand(os.Getenv("PROCTREE_UNDER_DIR"), next, after)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Printf("%s: %v\n", next, err)
	}
	os.Exit(0)
}

// underCommand is the process for command, a program of dir and its words, that starts rest.
func underCommand(dir, command, rest string) *exec.Cmd {
	argv := strings.Split(command, " ")
	cmd := exec.Command(filepath.Join(dir, argv[0]+".exe"), argv[1:]...)
	cmd.Env = append(os.Environ(), underTree+"="+rest, "PROCTREE_UNDER_DIR="+dir)
	return cmd
}

// TestWhatAProcessRunsUnder: Parent and Command, in trees of this test's own program under OpenCode's name
// and another's, with OpenCode 2.5.1's words, and what core/crew makes of them: whether the nearest
// OpenCode above is the user's shared server.
func TestWhatAProcessRunsUnder(t *testing.T) {
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"OpenCode", "wrapper", "asks"} { // copies: a link to a program that runs can't be deleted
		copyProgram(t, self, filepath.Join(dir, name+".exe"))
	}
	for _, c := range []struct{ tree, want string }{
		{"OpenCode serve --service", `shared true, <nil>; asks.exe, <nil>; under ["serve" "--service"], <nil>`},
		{"OpenCode serve --service|wrapper serve --stdio", `shared true, <nil>; asks.exe, <nil>; under ["serve" "--stdio"], <nil>`},
		{"OpenCode serve --stdio --port 0", `shared false, <nil>; asks.exe, <nil>; under ["serve" "--stdio" "--port" "0"], <nil>`},
		{"OpenCode serve --service|OpenCode --standalone|OpenCode serve --stdio --port 0", `shared false, <nil>; asks.exe, <nil>; under ["serve" "--stdio" "--port" "0"], <nil>`},
	} {
		first, rest, _ := strings.Cut(c.tree+"|asks", "|")
		if out, err := underCommand(dir, first, rest).CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != c.want {
			t.Errorf("under %s: %v\n got %s\nwant %s", c.tree, err, out, c.want)
		}
	}
}

// TestAProcessWhoseParentHasEndedHasNone: Windows still names the ended one's pid. And a pid that nobody
// has is an error, of either.
func TestAProcessWhoseParentHasEndedHasNone(t *testing.T) {
	self, name, err := Parent(os.Getpid())
	if err != nil || self != os.Getppid() || !strings.HasSuffix(name, ".exe") {
		t.Errorf("this process's parent: %d, %q, %v; want %d", self, name, err, os.Getppid())
	}
	if argv, err := Command(os.Getpid()); err != nil || !slices.Equal(argv, os.Args) {
		t.Errorf("this process's command line: %q, %v; want %q", argv, err, os.Args)
	}
	// the first starts a second and ends; the second sleeps until the cell ends it
	cmd := exec.Command("powershell", "-NoProfile", "-Command",
		`(Start-Process -PassThru -WindowStyle Hidden powershell '-NoProfile','-Command','Start-Sleep 60').Id`)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var left int
	if _, err := fmt.Sscan(string(out), &left); err != nil {
		t.Fatalf("the child's pid in %q: %v", out, err)
	}
	p, err := os.FindProcess(left)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Kill(); _, _ = p.Wait() })
	if parent, name, err := Parent(left); parent != 0 || !strings.EqualFold(name, "powershell.exe") || err != nil {
		t.Errorf("the parent of one whose starter has ended: %d, %q, %v; want none, and its name", parent, name, err)
	}
	if _, _, err := Parent(1); !errors.Is(err, windows.ERROR_NO_MORE_FILES) { // Windows' pids are multiples of four
		t.Errorf("the parent of a pid nobody has: %v", err)
	}
	if _, err := Command(1); err == nil {
		t.Error("the command line of a pid nobody has: no error")
	}
}

// copyProgram copies the program from to a new file at to.
func copyProgram(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}
