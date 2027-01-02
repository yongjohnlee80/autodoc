//go:build windows

package proctree

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// detach starts cmd in a process group of its own (a console's Ctrl+C never reaches it) and with no
// console at all, none inherited and none made (DETACHED_PROCESS, CREATE_NO_WINDOW).
func detach(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW
}

// alive is whether pid exists and has not ended: its handle, opened to wait on, is not yet
// signalled (a zero-time wait). The exit code cannot tell: STILL_ACTIVE (259) is also the code of a
// process that ended with 259, which a handle held anywhere keeps, pid and all. A pid that cannot be
// opened (none, or another user's) is not alive, as signal 0's error makes it on Unix.
func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, 0)
	return err == nil && ev == uint32(windows.WAIT_TIMEOUT)
}

// made is Made: by a handle, GetProcessTimes and a wait of no time. A handle that somebody holds keeps an
// ended process there to be opened, so its end is asked for too.
func made(pid int) (at string, gone bool, err error) {
	n, gone, err := madeAt(pid)
	if err != nil {
		return "", gone, err
	}
	return strconv.FormatUint(n, 10), false, nil
}

// madeAt is made's time as a number, a later process's the greater (100 ns each).
func madeAt(pid int) (at uint64, gone bool, err error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		// what OpenProcess answers for a pid nobody has; any other, a refusal say, is no word on it
		return 0, errors.Is(err, windows.ERROR_INVALID_PARAMETER), fmt.Errorf("process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var began, ended, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &began, &ended, &kernel, &user); err != nil {
		return 0, false, fmt.Errorf("process %d: %w", pid, err)
	}
	if ev, err := windows.WaitForSingleObject(h, 0); err == nil && ev == windows.WAIT_OBJECT_0 {
		return 0, true, fmt.Errorf("process %d has ended", pid)
	}
	return uint64(began.HighDateTime)<<32 | uint64(began.LowDateTime), false, nil
}

// parentOf is Parent, from a snapshot of the system's processes. Windows keeps the pid of a parent that has
// ended, and gives it to a later process: one made after its child is not its parent.
func parentOf(pid int) (int, string, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, "", fmt.Errorf("the system's processes: %w", err)
	}
	defer func() { _ = windows.CloseHandle(snap) }()
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil && e.ProcessID != uint32(pid); err = windows.Process32Next(snap, &e) {
	}
	if err != nil {
		return 0, "", fmt.Errorf("process %d: %w", pid, err)
	}
	name, parent := windows.UTF16ToString(e.ExeFile[:]), int(e.ParentProcessID)
	parentMade, gone, err := madeAt(parent)
	if gone {
		return 0, name, nil
	}
	if err != nil {
		return 0, name, err
	}
	own, _, err := madeAt(pid)
	if err != nil {
		return 0, name, err
	}
	if parentMade > own {
		return 0, name, nil
	}
	return parent, name, nil
}

// commandOf is Command, split as Windows's own programs split theirs.
func commandOf(pid int) ([]string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return nil, fmt.Errorf("process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	// a UNICODE_STRING and, after it, its text: at most 64 KiB. By words, for its alignment.
	buf := make([]uintptr, (64<<10+unsafe.Sizeof(windows.NTUnicodeString{}))/unsafe.Sizeof(uintptr(0))+1)
	size := uint32(uintptr(len(buf)) * unsafe.Sizeof(buf[0]))
	if err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), size, &size); err != nil {
		return nil, fmt.Errorf("process %d's command line: %w", pid, err)
	}
	argv, err := windows.DecomposeCommandLine((*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String())
	if err == nil && len(argv) == 0 {
		err = fmt.Errorf("process %d's command line is empty", pid)
	}
	return argv, err
}

// kernel32's console calls, which x/sys/windows does not wrap.
var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	getConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	freeConsole           = kernel32.NewProc("FreeConsole")
	setConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")
)

// releaseConsoleIfAlone frees the console when GetConsoleProcessList counts this process alone on
// it. It answers 0 with no console, and the whole count however short the list given it, so a list
// of two is enough to tell one from more. What takes the place of the console's handles is there before
// they go: when it can't be had, the process keeps its console.
func releaseConsoleIfAlone() bool {
	var pids [2]uint32
	n, _, _ := getConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	if n != 1 {
		return false
	}
	std := []*standardFile{{file: &os.Stdin, id: windows.STD_INPUT_HANDLE}, {file: &os.Stdout, id: windows.STD_OUTPUT_HANDLE}, {file: &os.Stderr, id: windows.STD_ERROR_HANDLE}}
	back := func() bool {
		for _, s := range std {
			s.back()
		}
		return false
	}
	for _, s := range std {
		if s.prepare() != nil {
			return back()
		}
	}
	logs, _ := log.Writer().(*os.File) // the log package has its own copy of the first os.Stderr
	if !isConsole(logs) {
		logs = nil
	}
	if ok, _, _ := freeConsole.Call(); ok == 0 {
		return back()
	}
	for _, s := range std {
		if s.null != nil {
			consoleFiles = append(consoleFiles, *s.file)
			*s.file = s.null
		}
	}
	if logs != nil {
		consoleFiles = append(consoleFiles, logs)
		log.SetOutput(os.Stderr)
	}
	return true
}

// takeCtrlC is SetConsoleCtrlHandler with no handler and FALSE: the process's mark to ignore Ctrl+C, which
// CREATE_NEW_PROCESS_GROUP sets and a child inherits, is taken away.
func takeCtrlC() error {
	if ok, _, err := setConsoleCtrlHandler.Call(0, 0); ok == 0 {
		return err
	}
	return nil
}

// noWindow makes cmd's console one without a window (CREATE_NO_WINDOW), unless this process has a console to
// share: GetConsoleProcessList counts nobody where there is none.
func noWindow(cmd *exec.Cmd) {
	var pid uint32
	if n, _, _ := getConsoleProcessList.Call(uintptr(unsafe.Pointer(&pid)), 1); n != 0 {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

// noTerminal gives cmd a console of its own that isn't shown, where it would share this process's.
func noTerminal(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

// consoleFiles are the files that were the console's. They are kept for good: one that is collected closes
// its handle, by a number that is another object's by then.
var consoleFiles []*os.File

func isConsole(f *os.File) bool {
	var mode uint32
	return f != nil && windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}

// standardFile is one of the process's standard files: Go's, and the system's handle of the same use. The
// console's handles are closed with it, and Windows gives their numbers to whatever is opened next. What is
// written to them then goes there, and a program started with them is handed those objects, or doesn't start
// at all when one can't be duplicated.
type standardFile struct {
	file **os.File
	id   uint32
	null *os.File       // what prepare opened, for a file that is the console's, or that is not there; else nil
	sys  windows.Handle // the system's, when it is the console's, and was replaced
}

// prepare opens what takes the console's place, and makes it the system's handle already. Go's file is left
// until the console has gone.
func (s *standardFile) prepare() error {
	now := *s.file
	if now == nil || isConsole(now) {
		var err error
		if s.null, err = os.OpenFile(os.DevNull, os.O_RDWR, 0); err != nil {
			return err
		}
		now = s.null
	}
	var mode uint32
	h, err := windows.GetStdHandle(s.id)
	if err != nil || windows.GetConsoleMode(h, &mode) != nil {
		return nil // no console's: it stays
	}
	if err := windows.SetStdHandle(s.id, windows.Handle(now.Fd())); err != nil {
		return err
	}
	s.sys = h
	return nil
}

// back undoes prepare: the process keeps its console.
func (s *standardFile) back() {
	if s.sys != 0 {
		_ = windows.SetStdHandle(s.id, s.sys)
	}
	if s.null != nil {
		_ = s.null.Close()
	}
}

// setStderrHandle makes f the process's standard error handle, the one the runtime writes a crash to.
func setStderrHandle(f *os.File) {
	_ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(f.Fd()))
}

// osTree is the tree's job: 0 when the root is not in one.
type osTree struct{ job windows.Handle }

// afterStart runs between the root's start, suspended, and its assignment to the job: a test holds
// the window open with it (nil otherwise).
var afterStart func()

// assignToJob is AssignProcessToJobObject; a test refuses with it, as an enclosing job may.
var assignToJob = windows.AssignProcessToJobObject

// startTree makes a job that ends its processes when its last handle closes, starts cmd suspended,
// puts it in the job and only then lets it run, so nothing it starts escapes the job. A job that
// cannot be made or taken leaves cmd on its own (t.alone).
func startTree(cmd *exec.Cmd) (*Tree, error) {
	t := &Tree{cmd: cmd}
	job, err := killOnCloseJob()
	if err != nil {
		t.alone = fmt.Errorf("no job holds its processes: %w", err)
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	noWindow(cmd)
	if err := cmd.Start(); err != nil {
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		return nil, err
	}
	if afterStart != nil {
		afterStart()
	}
	pid := uint32(cmd.Process.Pid) // cmd.Process holds its handle: the pid is the root's until Wait
	if job != 0 {
		if err := assign(job, pid); err != nil {
			_ = windows.CloseHandle(job)
			t.alone = fmt.Errorf("its processes are not held together: %w", err)
		} else {
			t.os.job = job
		}
	}
	if err := resume(pid); err != nil {
		t.close() // the job, with the root in it, ends it; Kill ends it when it is alone
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("it could not be started: %w", err)
	}
	return t, nil
}

// killOnCloseJob is a job, its handle not inherited, that ends every process in it when its last
// handle closes: Close's, or this process's end.
func killOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// assign puts the process pid in job. A process already in a job (this one's, inherited) is put
// in a job nested in it, which Windows allows unless that job forbids it.
func assign(job windows.Handle, pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return assignToJob(job, h)
}

// resume lets the suspended process pid run: its threads, of which a process just made has one.
func resume(pid uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)
	te := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	resumed := 0
	for err = windows.Thread32First(snap, &te); err == nil; err = windows.Thread32Next(snap, &te) {
		if te.OwnerProcessID != pid {
			continue
		}
		h, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, te.ThreadID)
		if err != nil {
			return err
		}
		_, err = windows.ResumeThread(h)
		_ = windows.CloseHandle(h)
		if err != nil {
			return err
		}
		resumed++
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return err
	}
	if resumed == 0 {
		return errors.New("no thread of it to resume")
	}
	return nil
}

// stop terminates the job, or the root when it is alone.
func (t *Tree) stop(bool) {
	if t.os.job != 0 {
		_ = windows.TerminateJobObject(t.os.job, 1)
		return
	}
	_ = t.cmd.Process.Kill()
}

// close closes the job: what is left in it ends.
func (t *Tree) close() {
	if t.os.job != 0 {
		_ = windows.CloseHandle(t.os.job)
		t.os.job = 0
	}
}
