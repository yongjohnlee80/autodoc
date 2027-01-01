//go:build windows

package proctree

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// program is one to run in this process's place, as it crosses the pipe between two of them. The one that waits
// may be an older build, from before an update: what it reads here must keep its meaning.
type program struct {
	Path      string
	Args, Env []string
}

// replace starts the program on this process's handles and waits for it, then exits with its code. A
// program that asks for another in its own place, which a window does at every switch of its session,
// doesn't wait as well: it hands that one to this process (handOver) and ends, and this one starts it. So
// one process waits, however many programs follow each other.
//
// A console's Ctrl+C and Ctrl+Break (os.Interrupt) reach both, and are the program's to answer: this
// process, which is only waiting, takes them on a channel nobody reads and lives on, or the shell
// would take the console back while the program still runs. signal.Ignore would not do: on Windows
// it leaves the console's default handler, which ends the process. The channel has one slot, as
// signal.Notify asks; Notify never blocks on it, so an event while one waits there is dropped, and
// none is read. A console's Close, logoff or shutdown is not taken: Windows ends every process on
// the console for those once its handlers return, the program with it, so nothing would be gained.
func replace(path string, args, env []string, ended func(Ended)) error {
	if ended == nil {
		ended = func(Ended) {}
	}
	next := program{path, args, env}
	if waiter != 0 {
		if _, err := os.Stat(path); err != nil { // the one that waits could tell nobody
			return err
		}
		if err := handOver(waiter, next); err == nil {
			os.Exit(0) // the program's own code is what is waited for
		}
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	for first := true; ; first = false {
		code, then, err := runInPlace(next, ended)
		switch {
		case err != nil && first:
			signal.Stop(interrupts)
			return err
		case err != nil: // whoever asked for it has ended
			ended(Ended{Path: next.Path, Err: err})
			fmt.Fprintf(os.Stderr, "starting %s: %v\n", next.Path, err)
			os.Exit(1)
		case then == nil:
			os.Exit(code)
		}
		next = *then
	}
}

// runInPlace runs p to its end: its exit code, and the program it handed over, nil for none. An error is
// that p did not start. One that handed none over is told of (ended).
func runInPlace(p program, ended func(Ended)) (code int, next *program, err error) {
	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, nil, 0); err != nil {
		return 0, nil, err
	}
	from := os.NewFile(uintptr(r), "handed over")
	defer func() { _ = from.Close() }()
	cmd := &exec.Cmd{Path: p.Path, Args: p.Args, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	cmd.Env = append(p.Env[:len(p.Env):len(p.Env)], fmt.Sprintf("%s=%d:%d", envWaiter, os.Getpid(), w))
	cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(w)}}
	if err = windows.SetHandleInformation(w, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err == nil {
		err = cmd.Start()
	}
	_ = windows.CloseHandle(w) // the program has its own; the pipe ends with it
	if err != nil {
		return 0, nil, err
	}
	began := time.Now()
	debug.FreeOSMemory() // this process only waits from here on
	b, rerr := io.ReadAll(from)
	_ = cmd.Wait() // its exit code is the answer, read below
	if rerr == nil && len(b) > 0 {
		var n program
		if json.Unmarshal(b, &n) == nil {
			return 0, &n, nil
		}
	}
	code = 1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	ended(Ended{Path: p.Path, Pid: cmd.Process.Pid, Code: code, Ran: time.Since(began)})
	return code, nil, nil
}

// envWaiter tells a program that a process waits in replace for it: that one's pid, and the handle of the
// pipe to it, "<pid>:<handle>".
const envWaiter = "AUTODOC_WAITER"

// waiter is that pipe; 0 when nobody waits. It is read as the process starts, before it starts any other:
// no program of this one's is to have the variable or the handle.
var waiter = takeWaiter()

func takeWaiter() windows.Handle {
	v, ok := os.LookupEnv(envWaiter)
	if !ok {
		return 0
	}
	_ = os.Unsetenv(envWaiter)
	pid, handle, _ := strings.Cut(v, ":")
	if pid != strconv.Itoa(os.Getppid()) { // another's: the handle is nothing here
		return 0
	}
	n, err := strconv.ParseUint(handle, 10, 64)
	if err != nil {
		return 0
	}
	h := windows.Handle(n)
	if t, err := windows.GetFileType(h); err != nil || t != windows.FILE_TYPE_PIPE {
		return 0
	}
	if windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, 0) != nil {
		return 0
	}
	return h
}

// handOver gives p to the process that waits at the other end of to.
func handOver(to windows.Handle, p program) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(to), "waiter")
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}
