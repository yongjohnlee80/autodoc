//go:build linux || darwin

package proctree

import (
	"errors"
	"os"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

// detachedFact is the helper's session id.
func detachedFact() string {
	sid, err := unix.Getsid(0)
	if err != nil {
		return "error " + err.Error()
	}
	return strconv.Itoa(sid)
}

// detached is whether the helper's session is not this process's: setsid gave it its own.
func detached(t *testing.T, fact string) bool {
	t.Helper()
	mine, err := unix.Getsid(0)
	if err != nil {
		t.Fatal(err)
	}
	return fact != strconv.Itoa(mine) && fact != "" && fact[0] != 'e'
}

// Unix has no console to give up.
func TestReleasingTheConsoleDoesNothingOnUnix(t *testing.T) {
	if ReleaseConsoleIfAlone() {
		t.Error("ReleaseConsoleIfAlone reported a console given up on Unix")
	}
}

// What a process runs under, and its command line, are told on Windows alone: here core/crew reads the system's
// own table, and is told so, not given a process without a parent.
func TestAProcessIsNotDescribedOnUnix(t *testing.T) {
	pid := os.Getpid()
	if parent, name, err := Parent(pid); !errors.Is(err, errors.ErrUnsupported) || parent != 0 || name != "" {
		t.Errorf("Parent: %d, %q, %v; want ErrUnsupported alone", parent, name, err)
	}
	if argv, err := Command(pid); !errors.Is(err, errors.ErrUnsupported) || argv != nil {
		t.Errorf("Command: %q, %v; want ErrUnsupported alone", argv, err)
	}
}
