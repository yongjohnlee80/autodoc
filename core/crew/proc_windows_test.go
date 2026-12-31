//go:build windows

package crew

import (
	"os"
	"os/exec"
	"testing"
)

// TestAWindowsProcessHasAReference: it names a live process as live, and one that has ended, a later one
// with its pid, or none, as gone. An ended one is told also while a handle keeps it there to be opened. A
// reference of another system's is no word on any process.
func TestAWindowsProcessHasAReference(t *testing.T) {
	ref, err := ProcRef(os.Getpid())
	if err != nil {
		t.Fatalf("this process: %v", err)
	}
	p, ok := parseProc(ref)
	if !ok || p.pid != os.Getpid() || p.String() != ref {
		t.Fatalf("%q doesn't parse back to this process", ref)
	}
	if ProcGone(ref) {
		t.Fatalf("this process reads as gone: %s", ref)
	}
	later := p
	later.start += "1"
	if !ProcGone(later.String()) {
		t.Error("a process of another time with this pid reads as live")
	}
	other := p
	other.boot = "4f1c0f6e-0000-0000-0000-000000000000"
	if ProcGone(other.String()) {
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
	child, err := ProcRef(pid)
	if err != nil || ProcGone(child) {
		t.Errorf("a child that runs: %q, %v, gone %v", child, err, ProcGone(child))
	}
	held, err := os.FindProcess(pid) // a handle on it past its end
	if err != nil {
		t.Fatal(err)
	}
	_ = in.Close()
	_ = cmd.Wait()
	if !ProcGone(child) {
		t.Errorf("a child that has ended, a handle on it held, reads as live: %s", child)
	}
	if _, err := ProcRef(pid); err == nil {
		t.Error("a reference was made for a process that has ended")
	}
	_ = held.Release()
	if !ProcGone(child) {
		t.Errorf("a child that has ended reads as live: %s", child)
	}
}
