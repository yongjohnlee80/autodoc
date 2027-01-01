//go:build windows

package proctree

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
)

var getConsoleWindow = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")

// detachedFact is whether the helper has a console: none, when it was started detached.
func detachedFact() string {
	if h, _, _ := getConsoleWindow.Call(); h != 0 {
		return "console"
	}
	return "no console"
}

// detached is whether the helper has no console, none inherited and none made.
func detached(t *testing.T, fact string) bool {
	t.Helper()
	return fact == "no console"
}

// A process that ended with exit code 259, STILL_ACTIVE's value, while a handle to it is held (so its
// pid is kept) is not Alive; while it runs, it is. The helper is this test binary run again.
func TestAProcessThatEndedWith259IsNotAlive(t *testing.T) {
	if os.Getenv("PROCTREE_EXIT259") != "" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(259)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAProcessThatEndedWith259IsNotAlive$")
	cmd.Env = append(os.Environ(), "PROCTREE_EXIT259=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("OpenProcess(%d): %v", pid, err)
	}
	defer windows.CloseHandle(h) // held past the end: the pid stays the ended process's
	if !Alive(pid) {
		t.Errorf("Alive(%d) of the running program is false", pid)
	}
	_ = in.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the helper did not end when its stdin closed")
	}
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil || code != 259 {
		t.Fatalf("the helper ended with %d (%v); the cell needs 259, STILL_ACTIVE's value", code, err)
	}
	if Alive(pid) {
		t.Errorf("Alive(%d) of a program that ended with 259 is true", pid)
	}
}

// A program that gave up its console still has somewhere to fail: what it writes to standard error
// and a runtime crash's report both reach the file SetStderr gave it. What the desktop shows is
// another matter, for a check on one.
func TestWhatFollowsGivingUpTheConsoleReachesTheLog(t *testing.T) {
	report := filepath.Join(t.TempDir(), "log")
	cmd := exec.Command(os.Args[0], "-test.run=^TestAProgramGivesUpItsConsoleOnlyWhenAlone$")
	cmd.Env = procenv.Env(os.Environ()).With("PROCTREE_CONSOLE=crash", "PROCTREE_REPORT="+report)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE}
	if err := cmd.Run(); err == nil {
		t.Error("the helper's panic did not end it with a failure")
	}
	got, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("no log: %v", err)
	}
	for _, want := range []string{"said on stderr", "logged", "a crash's report", "goroutine"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("the log lacks %q:\n%s", want, got)
		}
	}
}

// reportConsole gives up the console if alone on it and writes what it saw to the report file:
// whether it had a console, whether ReleaseConsoleIfAlone said it gave it up, and whether it has one
// after. A file, since a program on its own console has no output the test can read.
func reportConsole() {
	had := consoleWindow()
	dropped := ReleaseConsoleIfAlone()
	_ = os.WriteFile(os.Getenv("PROCTREE_REPORT"), []byte(fmt.Sprintf("had=%v dropped=%v after=%v", had, dropped, consoleWindow())), 0o600)
}

func consoleWindow() bool {
	h, _, _ := getConsoleWindow.Call()
	return h != 0
}

// With --gui's rule: a program alone on its console gives it up; one sharing it, as with the shell
// that started it, keeps it; one with no console has nothing to give up. Each helper is this test
// binary on a console made for it. What a person sees (no window left, no flash from the shortcut)
// is the desktop's to show, not this cell's.
func TestAProgramGivesUpItsConsoleOnlyWhenAlone(t *testing.T) {
	const run = "-test.run=^TestAProgramGivesUpItsConsoleOnlyWhenAlone$"
	switch os.Getenv("PROCTREE_CONSOLE") {
	case "report":
		reportConsole()
		os.Exit(0)
	case "crash": // alone on the console: what it says after giving that up must reach the log
		if ReleaseConsoleIfAlone() {
			f, err := os.Create(os.Getenv("PROCTREE_REPORT"))
			if err != nil {
				os.Exit(3)
			}
			SetStderr(f)
			fmt.Fprintln(os.Stderr, "said on stderr")
			log.Print("logged")
			panic("a crash's report")
		}
		os.Exit(4)
	case "share": // on the new console; the report comes from a child that inherits it
		child := exec.Command(os.Args[0], run)
		child.Env = procenv.Env(os.Environ()).With("PROCTREE_CONSOLE=report")
		_ = child.Run()
		os.Exit(0)
	}
	for _, c := range []struct {
		name, role string
		flags      uint32
		want       string
	}{
		{"alone", "report", windows.CREATE_NEW_CONSOLE, "had=true dropped=true after=false"},
		{"shared", "share", windows.CREATE_NEW_CONSOLE, "had=true dropped=false after=true"},
		{"none", "report", windows.DETACHED_PROCESS, "had=false dropped=false after=false"},
	} {
		t.Run(c.name, func(t *testing.T) {
			report := filepath.Join(t.TempDir(), "report")
			cmd := exec.Command(os.Args[0], run)
			cmd.Env = procenv.Env(os.Environ()).With("PROCTREE_CONSOLE="+c.role, "PROCTREE_REPORT="+report)
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: c.flags}
			if err := cmd.Run(); err != nil {
				t.Fatalf("the helper: %v", err)
			}
			got, err := os.ReadFile(report)
			if err != nil {
				t.Fatalf("no report from the helper: %v", err)
			}
			if string(got) != c.want {
				t.Errorf("%s: %s, want %s", c.name, got, c.want)
			}
		})
	}
}

// TestAProgramStartedByAWindowHasNoWindowOfItsOwn: a console program that is started with NoWindow, or as a
// tree, by a process without a console gets one that shows no window; started plainly it gets a window, which
// is what the cell would miss otherwise. Started by a process with a console it is on that one.
func TestAProgramStartedByAWindowHasNoWindowOfItsOwn(t *testing.T) {
	const run = "-test.run=^TestAProgramStartedByAWindowHasNoWindowOfItsOwn$"
	window := func() uintptr { h, _, _ := getConsoleWindow.Call(); return h }
	role := os.Getenv("PROCTREE_NOWINDOW")
	if role == "child" {
		fmt.Print(window())
		os.Exit(0)
	}
	if role != "" { // the process that starts one; its report says whose window the child's console has
		child := exec.Command(os.Args[0], run)
		child.Env = procenv.Env(os.Environ()).With("PROCTREE_NOWINDOW=child")
		var said strings.Builder
		child.Stdout = &said
		var err error
		switch role {
		case "plain":
			err = child.Run()
		case "nowindow":
			err = NoWindow(child).Run()
		case "tree":
			if _, err = StartTree(child); err == nil {
				err = child.Wait()
			}
		}
		what := "its own"
		switch said.String() {
		case "0":
			what = "none"
		case fmt.Sprint(window()):
			what = "its starter's"
		}
		if err != nil {
			what = err.Error()
		}
		_ = os.WriteFile(os.Getenv("PROCTREE_REPORT"), []byte(what), 0o600)
		os.Exit(0)
	}
	for _, c := range []struct {
		name, role string
		flags      uint32
		want       string
	}{
		{"plainly, by one without a console", "plain", windows.DETACHED_PROCESS, "its own"},
		{"by one without a console", "nowindow", windows.DETACHED_PROCESS, "none"},
		{"as a tree, by one without a console", "tree", windows.DETACHED_PROCESS, "none"},
		{"by one with a console", "nowindow", windows.CREATE_NEW_CONSOLE, "its starter's"},
	} {
		t.Run(c.name, func(t *testing.T) {
			report := filepath.Join(t.TempDir(), "report")
			cmd := exec.Command(os.Args[0], run)
			cmd.Env = procenv.Env(os.Environ()).With("PROCTREE_NOWINDOW="+c.role, "PROCTREE_REPORT="+report)
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: c.flags}
			if err := cmd.Run(); err != nil {
				t.Fatalf("the helper: %v", err)
			}
			if got, err := os.ReadFile(report); err != nil || string(got) != c.want {
				t.Errorf("the child's console has the window %q (%v), want %q", got, err, c.want)
			}
		})
	}
}

// TestAProgramWithoutItsConsoleStartsAnother: one that gave up its console starts a program on its own
// standard files, as Replace does, however many objects have taken the numbers of the console's handles,
// and collecting the console's files closes none of those. What the log package writes is in its standard
// error, whose first copy that package has. A standard file that was no console's is kept.
func TestAProgramWithoutItsConsoleStartsAnother(t *testing.T) {
	const run = "-test.run=^TestAProgramWithoutItsConsoleStartsAnother$"
	switch os.Getenv("PROCTREE_LEFT") {
	case "second":
		fmt.Fprintln(os.Stderr, "the second's word")
		os.Exit(0)
	case "first":
		said := func(what string) { _ = os.WriteFile(os.Getenv("PROCTREE_REPORT"), []byte(what), 0o600) }
		kept, err := os.Create(os.Getenv("PROCTREE_REPORT") + ".stderr")
		if err != nil {
			said(err.Error())
			os.Exit(0)
		}
		was := []*os.File{os.Stdin, os.Stderr}
		os.Stdin, os.Stderr = nil, kept // none, and no console's, while the system's handles are
		defer runtime.KeepAlive(was)
		if !ReleaseConsoleIfAlone() {
			said("it was not alone on its console")
			os.Exit(0)
		}
		var events []windows.Handle // they take the numbers that are free
		for range 64 {
			h, err := windows.CreateEvent(nil, 1, 0, nil)
			if err != nil {
				said("an event: " + err.Error())
				os.Exit(0)
			}
			events = append(events, h)
		}
		for range 3 {
			runtime.GC()
			time.Sleep(20 * time.Millisecond) // the collected files' handles are closed beside it
		}
		for _, h := range events {
			if err := windows.SetEvent(h); err != nil {
				said("an event was closed: " + err.Error())
				os.Exit(0)
			}
		}
		for id, f := range map[uint32]*os.File{windows.STD_INPUT_HANDLE: os.Stdin, windows.STD_OUTPUT_HANDLE: os.Stdout, windows.STD_ERROR_HANDLE: os.Stderr} {
			_, err := windows.GetFileType(windows.Handle(f.Fd()))
			if h, _ := windows.GetStdHandle(id); err != nil || h != windows.Handle(f.Fd()) {
				said(fmt.Sprintf("standard file %d: %v; its handle is %#x, the system's %#x", int32(id), err, f.Fd(), h))
				os.Exit(0)
			}
		}
		log.Print("a line of the log")
		cmd := exec.Command(os.Args[0], run)
		cmd.Env = procenv.Env(os.Environ()).With("PROCTREE_LEFT=second")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		said(fmt.Sprintf("started: %v", cmd.Run()))
		os.Exit(0)
	}
	report := filepath.Join(t.TempDir(), "report")
	t.Setenv("PROCTREE_REPORT", report)
	t.Setenv("PROCTREE_LEFT", "first")
	// as Explorer starts it: on a console made for it, whose handles are its standard ones. os/exec would
	// give it others
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{os.Args[0], run}))
	if err != nil {
		t.Fatal(err)
	}
	si := &windows.StartupInfo{Flags: windows.STARTF_USESHOWWINDOW, ShowWindow: windows.SW_HIDE}
	si.Cb = uint32(unsafe.Sizeof(*si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, line, nil, nil, false, windows.CREATE_NEW_CONSOLE, nil, nil, si, &pi); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = windows.CloseHandle(pi.Thread), windows.CloseHandle(pi.Process) }()
	if ev, err := windows.WaitForSingleObject(pi.Process, 30_000); err != nil || ev != windows.WAIT_OBJECT_0 {
		_ = windows.TerminateProcess(pi.Process, 1)
		t.Fatalf("the program did not end: %#x, %v", ev, err)
	}
	if got, err := os.ReadFile(report); err != nil || string(got) != "started: <nil>" {
		t.Errorf("%q, %v", got, err)
	}
	if got, err := os.ReadFile(report + ".stderr"); err != nil || !strings.Contains(string(got), "the second's word") || !strings.Contains(string(got), "a line of the log") {
		t.Errorf("its standard error, a file, has %q, %v", got, err)
	}
}

// Replace outlives a console's Ctrl+Break, which reaches every process in the group: the program
// answers it, and whoever waits on the process that replaced itself sees the program's exit code.
// Ctrl+C reaches Go as the same os.Interrupt, but Windows sends it only to every process on the
// console (group 0), this test's own among them, so the Break is the one sent here. The helpers are
// this test binary run again, in a process group of their own, which the Break is sent to.
func TestReplaceOutlivesAConsoleBreak(t *testing.T) {
	const run = "-test.run=^TestReplaceOutlivesAConsoleBreak$"
	switch os.Getenv("PROCTREE_BREAK") {
	case "first":
		err := Replace(os.Args[0], []string{os.Args[0], run}, procenv.Env(os.Environ()).With("PROCTREE_BREAK=second"), nil)
		os.Stdout.WriteString("Replace returned: " + err.Error() + "\n")
		os.Exit(9)
	case "second":
		heard := make(chan os.Signal, 1)
		signal.Notify(heard, os.Interrupt)
		os.Stdout.WriteString("the program waits\n")
		select {
		case <-heard:
			os.Stdout.WriteString("the program heard the break\n")
			os.Exit(37)
		case <-time.After(20 * time.Second):
			os.Stdout.WriteString("the program heard nothing\n")
			os.Exit(8)
		}
	}
	var pids [1]uint32
	if n, _, _ := getConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids))); n == 0 {
		t.Skip("this test process has no console to send a Ctrl+Break on")
	}
	cmd := exec.Command(os.Args[0], run)
	cmd.Env = append(os.Environ(), "PROCTREE_BREAK=first")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(out)
	// the program runs, so the process that replaced itself is waiting on it, its interrupts taken
	if line, err := r.ReadString('\n'); line != "the program waits\n" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("the program did not start: %q, %v", line, err)
	}
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("GenerateConsoleCtrlEvent: %v", err)
	}
	rest, _ := io.ReadAll(r)
	err = cmd.Wait()
	if !strings.Contains(string(rest), "the program heard the break") {
		t.Errorf("the Break never reached the program: %q", rest)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 37 {
		t.Errorf("the process that replaced itself ended with %v (%#x); want the program's exit code, 37", err, uint32(cmd.ProcessState.ExitCode()))
	}
}

// TestOneProcessWaitsHoweverManyFollow: three programs run in each other's place, and the first process alone
// waits for them: each is started by it, the one before has ended by then, and the last one's exit code is
// what is seen outside, and told of there. None is told of the pipe by its environment once it runs.
func TestOneProcessWaitsHoweverManyFollow(t *testing.T) {
	const run = "-test.run=^TestOneProcessWaitsHoweverManyFollow$"
	const last = 4
	if v := os.Getenv("PROCTREE_CHAIN"); v != "" {
		n, before, _ := strings.Cut(v, " ")
		i, _ := strconv.Atoi(n)
		was, _ := strconv.Atoi(before)
		_, told := os.LookupEnv(envWaiter)
		if i == last {
			fmt.Printf("last %d\n", os.Getpid())
		}
		fmt.Printf("chain %d parent %d before-alive %v told %v\n", i, os.Getppid(), i > 2 && Alive(was), told)
		if i == last {
			os.Exit(37)
		}
		if i == 1 {
			fmt.Printf("waiter %d\n", os.Getpid())
		}
		err := Replace(os.Args[0], []string{os.Args[0], run}, procenv.Env(os.Environ()).With(fmt.Sprintf("PROCTREE_CHAIN=%d %d", i+1, os.Getpid())),
			func(e Ended) { fmt.Printf("told of %d: code %d, ran %v, %v\n", e.Pid, e.Code, e.Ran > 0, e.Err) })
		fmt.Println("Replace returned:", err)
		os.Exit(9)
	}
	cmd := exec.Command(os.Args[0], run)
	cmd.Env = append(os.Environ(), "PROCTREE_CHAIN=1 0")
	b, err := cmd.Output()
	out := string(b)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 37 {
		t.Errorf("ended with %v; want the last program's exit code, 37", err)
	}
	_, after, ok := strings.Cut(out, "waiter ")
	pid, _, _ := strings.Cut(after, "\n")
	if !ok {
		t.Fatalf("the first said nothing: %q", out)
	}
	for i := 2; i <= last; i++ {
		if want := fmt.Sprintf("chain %d parent %s before-alive false told false", i, strings.TrimSpace(pid)); !strings.Contains(out, want) {
			t.Errorf("want %q in\n%s", want, out)
		}
	}
	// the one that waited says how the last one ended, and nothing of those that handed over
	_, after, _ = strings.Cut(out, "last ")
	lastPid, _, _ := strings.Cut(after, "\n")
	if want := fmt.Sprintf("told of %s: code 37, ran true, <nil>", strings.TrimSpace(lastPid)); !strings.Contains(out, want) || strings.Count(out, "told of ") != 1 {
		t.Errorf("want %q, and it alone, in\n%s", want, out)
	}
}

// TestWhenAProcessWasMade: a live process has a time, the same each time it is asked. One that has ended is
// gone, also while a handle keeps it there to be opened, and so is a pid that nobody has.
func TestWhenAProcessWasMade(t *testing.T) {
	at, gone, err := Made(os.Getpid())
	if again, _, _ := Made(os.Getpid()); at == "" || at != again || gone || err != nil {
		t.Fatalf("this process: %q, then %q, gone %v, %v", at, again, gone, err)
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
	if at, gone, err := Made(pid); at == "" || gone || err != nil {
		t.Errorf("a child that runs: %q, gone %v, %v", at, gone, err)
	}
	held, err := os.FindProcess(pid) // a handle on it past its end
	if err != nil {
		t.Fatal(err)
	}
	_ = in.Close()
	_ = cmd.Wait()
	if at, gone, err := Made(pid); at != "" || !gone || err == nil {
		t.Errorf("a child that has ended, a handle on it held: %q, gone %v, %v", at, gone, err)
	}
	_ = held.Release()
	if _, gone, err := Made(1); !gone || err == nil { // Windows' pids are multiples of four
		t.Errorf("a pid that nobody has: gone %v, %v", gone, err)
	}
}
