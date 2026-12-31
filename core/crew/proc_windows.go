//go:build windows

package crew

import (
	"errors"
	"fmt"
	"strconv"

	"golang.org/x/sys/windows"
)

// Windows has no /proc: a process is asked after by a handle. A reference is
// "windows:windows:<pid>:<created>", created in 100 ns since 1601 UTC: no two processes have one pid and
// one time, in whatever boot, so the boot's part and the namespace's are constants.
var procs procReader = windowsProcs{}

// windowsNS stands in for the boot id and the pid namespace, which Windows doesn't have.
const windowsNS = "windows"

type windowsProcs struct{}

// created is when pid's process was made. gone is that no process has that pid, or that the one that had
// it has ended: a handle somebody holds keeps an ended one there to be opened.
func created(pid int) (at string, gone bool, err error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		// what OpenProcess answers for a pid nobody has; any other, a refusal say, is no word on it
		return "", errors.Is(err, windows.ERROR_INVALID_PARAMETER), fmt.Errorf("crew: process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var made, ended, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &made, &ended, &kernel, &user); err != nil {
		return "", false, fmt.Errorf("crew: process %d: %w", pid, err)
	}
	at = strconv.FormatUint(uint64(made.HighDateTime)<<32|uint64(made.LowDateTime), 10)
	if ev, err := windows.WaitForSingleObject(h, 0); err == nil && ev == windows.WAIT_OBJECT_0 {
		return at, true, fmt.Errorf("crew: process %d has ended", pid)
	}
	return at, false, nil
}

func (windowsProcs) ref(pid int) (procRef, error) {
	at, _, err := created(pid)
	if err != nil {
		return procRef{}, err
	}
	return procRef{boot: windowsNS, ns: windowsNS, pid: pid, start: at}, nil
}

func (windowsProcs) dead(p procRef) bool {
	if p.boot != windowsNS || p.ns != windowsNS {
		return false // not a reference this system made
	}
	at, gone, err := created(p.pid)
	if gone {
		return true
	}
	return err == nil && at != p.start // the pid is a later process's now
}

// ancestorNamed isn't told on Windows: only an agy agent's bridge asks, which has no Windows side.
func ancestorNamed(string) (int, bool) { return 0, false }
