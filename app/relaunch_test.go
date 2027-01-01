package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/proctree"
	"github.com/yongjohnlee80/autodoc/tui"
)

// TestARelaunchExecsThisProgramsPathWithItsArguments: a run that ended with tui.ErrRelaunch, joined
// with others or not, execs the binary at this program's path with the same arguments and
// environment; any other ending passes through untouched.
func TestARelaunchExecsThisProgramsPathWithItsArguments(t *testing.T) {
	was := execProgram
	defer func() { execProgram = was }()
	var gotPath string
	var gotArgs []string
	execProgram = func(path string, args, env []string, _ func(proctree.Ended)) error {
		gotPath, gotArgs = path, args
		return errors.New("stand-in: not replaced")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for i, runErr := range []error{tui.ErrRelaunch, errors.Join(tui.ErrRelaunch, errors.New("a close failed")), fmt.Errorf("wrapped: %w", tui.ErrRelaunch)} {
		gotPath, gotArgs = "", nil
		err := afterRun(runErr, dir)
		if gotPath != exe || !slices.Equal(gotArgs, os.Args) {
			t.Fatalf("%v: exec'd %q %q, want %q %q", runErr, gotPath, gotArgs, exe, os.Args)
		}
		if err == nil {
			t.Fatalf("%v: an exec that failed returned no error", runErr)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, relaunchLogName)); strings.Count(string(b), "did not start: stand-in") != i+1 {
			t.Fatalf("%v: the log says %q", runErr, b)
		}
	}
	other := errors.New("the UI failed")
	for _, runErr := range []error{nil, other} {
		gotPath = ""
		if err := afterRun(runErr, ""); err != runErr || gotPath != "" {
			t.Fatalf("%v: afterRun %v, exec'd %q", runErr, err, gotPath)
		}
	}
}

// TestARelaunchThatWentWrongLeavesALine: one that didn't start, failed or ended early is in the log, each
// beside those before it, and a run as it should be is not; a log grown too large is begun afresh.
func TestARelaunchThatWentWrongLeavesALine(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	at := time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC)
	log := func() string { b, _ := os.ReadFile(filepath.Join(dir, relaunchLogName)); return string(b) }
	noteRelaunch(dir, proctree.Ended{Path: "autodoc", Pid: 7, Ran: time.Hour}, at)
	if got := log(); got != "" {
		t.Errorf("a run as it should be: %q", got)
	}
	noteRelaunch(dir, proctree.Ended{Path: "autodoc", Err: errors.New("no such file")}, at)
	noteRelaunch(dir, proctree.Ended{Path: "autodoc", Pid: 7, Code: 2, Ran: time.Hour}, at)
	noteRelaunch(dir, proctree.Ended{Path: "autodoc", Pid: 8, Ran: 1500 * time.Millisecond}, at)
	const each = "2027-01-01T08:00:00Z relaunched autodoc: "
	early := each + "process 8 ended after 1.5s with code 0 (0x0)\n"
	if got, want := log(), each+"did not start: no such file\n"+each+"process 7 ended after 1h0m0s with code 2 (0x2)\n"+early; got != want {
		t.Errorf("the log:\n%s\nwant:\n%s", got, want)
	}
	if err := os.WriteFile(filepath.Join(dir, relaunchLogName), []byte(strings.Repeat("x", maxRelaunchLog+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	noteRelaunch(dir, proctree.Ended{Path: "autodoc", Pid: 8, Ran: 1500 * time.Millisecond}, at)
	if got := log(); got != early {
		t.Errorf("after it grew too large: %d bytes, want one line", len(got))
	}
}
