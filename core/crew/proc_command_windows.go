package crew

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// procArgv is pid's command line, split as Windows's own programs split theirs.
func procArgv(pid int) ([]string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	// a UNICODE_STRING and, after it, its text: at most 64 KiB. By words, for its alignment.
	buf := make([]uintptr, (64<<10+unsafe.Sizeof(windows.NTUnicodeString{}))/unsafe.Sizeof(uintptr(0))+1)
	size := uint32(uintptr(len(buf)) * unsafe.Sizeof(buf[0]))
	if err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), size, &size); err != nil {
		return nil, fmt.Errorf("crew: reading process %d's command line: %w", pid, err)
	}
	argv, err := windows.DecomposeCommandLine((*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String())
	if err == nil && len(argv) == 0 {
		err = fmt.Errorf("crew: process %d's command line is empty", pid)
	}
	return argv, err
}

// procParent is pid's parent and its program's name (opencode.exe). Windows keeps the pid of a parent
// that has ended, and gives it to a later process: one made after its child is not its parent, and
// the parent is then 0, none.
func procParent(pid int) (int, string, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = windows.CloseHandle(snap) }()
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil && e.ProcessID != uint32(pid); err = windows.Process32Next(snap, &e) {
	}
	if err != nil {
		return 0, "", fmt.Errorf("crew: finding process %d: %w", pid, err)
	}
	name := windows.UTF16ToString(e.ExeFile[:])
	parentMade, err := procMadeAt(e.ParentProcessID)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) { // no such process
		return 0, name, nil
	}
	if err != nil {
		return 0, name, err
	}
	made, err := procMadeAt(uint32(pid))
	if err != nil {
		return 0, name, err
	}
	if parentMade > made {
		return 0, name, nil
	}
	return int(e.ParentProcessID), name, nil
}

// procMadeAt is when process pid was made, in Windows's count (100 ns).
func procMadeAt(pid uint32) (int64, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var made, ended, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &made, &ended, &kernel, &user); err != nil {
		return 0, err
	}
	return made.Nanoseconds(), nil
}
