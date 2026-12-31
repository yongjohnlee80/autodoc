//go:build windows

package app

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// TestAWindowsProcessHasAReference: it names a live process as live, and one that has ended, or a later one
// with its pid, as gone. An ended one is told also while a handle keeps it there to be opened. A reference of
// another system's is no word on any process.
func TestAWindowsProcessHasAReference(t *testing.T) {
	ref, err := crew.ProcRef(os.Getpid())
	if err != nil {
		t.Fatalf("this process: %v", err)
	}
	if !strings.Contains(ref, ":"+strconv.Itoa(os.Getpid())+":") {
		t.Fatalf("%q doesn't name this process", ref)
	}
	if crew.ProcGone(ref) {
		t.Fatalf("this process reads as gone: %s", ref)
	}
	if !crew.ProcGone(ref + "1") {
		t.Error("a process of another time with this pid reads as live")
	}
	if crew.ProcGone("4f1c0f6e-0000-0000-0000-000000000000" + strings.TrimPrefix(ref, "made")) {
		t.Error("another system's reference reads as gone")
	}

	cmd := exec.Command("cmd", "/c", "set /p x=") // it waits for a line
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	child, err := crew.ProcRef(pid)
	if err != nil || crew.ProcGone(child) {
		t.Errorf("a child that runs: %q, %v, gone %v", child, err, crew.ProcGone(child))
	}
	held, err := os.FindProcess(pid) // a handle on it past its end
	if err != nil {
		t.Fatal(err)
	}
	_ = in.Close()
	_ = cmd.Wait()
	if !crew.ProcGone(child) {
		t.Errorf("a child that has ended, a handle on it held, reads as live: %s", child)
	}
	if _, err := crew.ProcRef(pid); err == nil {
		t.Error("a reference was made for a process that has ended")
	}
	_ = held.Release()
	if !crew.ProcGone(child) {
		t.Errorf("a child that has ended reads as live: %s", child)
	}
}
