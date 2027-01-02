// Package proctree starts and watches the processes AutoDoc runs apart from itself: a program started
// detached (StartDetached) lives on in a session, or console, of its own once its starter ends, as the
// daemon a client spawns does; and whether a process is still there (Alive) is asked by its pid, of a
// process this one need not have started.
//
// The OS-specific part, how a process is detached and how a pid is asked after, is in this package's
// per-OS files (a new session on Unix; a new process group with no console on Windows); what they
// share is here. unsupported.go fails the build on any other OS, naming the seam. A plugin runs as
// a Tree, so its stop ends what it started too.
package proctree

import (
	"log"
	"os"
	"os/exec"
	"time"
)

// StartDetached starts cmd in a session (on Windows, a process group and no console) of its own, so
// it lives on when this process, its terminal or its console ends, and no signal sent to this one's
// group reaches it. cmd is otherwise as the caller made it (its environment, its output); the caller
// still Waits on it to reap it.
func StartDetached(cmd *exec.Cmd) error {
	detach(cmd)
	return cmd.Start()
}

// TakeCtrlC has Ctrl+C end what this process starts from now on, as it does in any terminal. On Windows a
// process started with StartDetached is told to ignore it, being in a group of its own, and hands that on to
// every program it starts, those on a console of their own too. Elsewhere it changes nothing.
func TakeCtrlC() error { return takeCtrlC() }

// Apart is argv run in a memory group of its own, named name: when the group this process is in runs
// out of memory, the system may end all of it, and a session of its own (StartDetached) does not leave
// it. nil where nothing offers that: only systemd does, for a user whose manager runs, which is known
// once the command has run. The process that it starts becomes argv's, with the same pid.
func Apart(name string, argv []string) []string {
	run, err := exec.LookPath("systemd-run")
	if err != nil {
		return nil
	}
	return append([]string{run, "--user", "--scope", "--quiet", "--collect", "--unit=" + name, "--"}, argv...)
}

// Replace runs the program at path in this process's place, with args (args[0] its name) and env;
// it returns only when the program could not be started. On Unix the process becomes it (exec). On
// Windows, which has no exec, this process starts it on the same console and handles, waits for it
// and exits with its exit code, so whoever waits on this process sees the program's. A program that is
// itself in another's place there hands the next one to the process that waits, and ends: one waits, never
// a chain of them. The program starts in the folder of the process that waits.
//
// ended, when not nil, is told by the process that waits how each program ended that asked for no other
// in its place: whoever started it has gone, and can't say. On Unix nobody waits, and nothing is told.
func Replace(path string, args, env []string, ended func(Ended)) error {
	return replace(path, args, env, ended)
}

// Ended is how a program that ran in another's place ended.
type Ended struct {
	Path      string
	Pid, Code int
	Ran       time.Duration
	Err       error // it did not start: Pid, Code and Ran say nothing
}

// ReleaseConsoleIfAlone gives up this process's console when no other process shares it, and
// reports whether it did. A console-subsystem program started from a shortcut gets a console window
// of its own, which a window of the program's would otherwise stand beside; started from a shell it
// shares the shell's console and keeps it, so its output and exit code stay. Windows alone has
// consoles to give up: elsewhere it does nothing and returns false.
func ReleaseConsoleIfAlone() bool { return releaseConsoleIfAlone() }

// NoWindow has cmd open no console window of its own, and answers it. On Windows a console program started
// by a process without a console, as a window from the Start menu is (ReleaseConsoleIfAlone), gets a new one,
// and the user sees it: closed, it ends the program. Where this process has a console, cmd shares that as
// before. Elsewhere it changes nothing.
func NoWindow(cmd *exec.Cmd) *exec.Cmd {
	noWindow(cmd)
	return cmd
}

// NoTerminal has cmd run without this process's terminal, and answers it: one that reads and draws on a terminal
// itself has nobody else ask its user there, or write over what it drew. On Unix cmd leads a session of its own, in
// which there is no /dev/tty to open, whatever its streams are; on Windows its console is its own and isn't shown.
func NoTerminal(cmd *exec.Cmd) *exec.Cmd {
	noTerminal(cmd)
	return cmd
}

// SetStderr sends this process's standard error to f: os.Stderr, and on Windows the OS's own handle
// too, so a runtime crash's report lands there rather than on a console that has gone.
func SetStderr(f *os.File) {
	if w, ok := log.Writer().(*os.File); ok && w == os.Stderr {
		log.SetOutput(f) // the log package has a copy of its own
	}
	os.Stderr = f
	setStderrHandle(f)
}

// Alive is whether a process with pid exists now. It sends nothing to the process.
func Alive(pid int) bool { return pid > 0 && alive(pid) }

// Made is when pid's process was made, in the system's own count: with the pid, it names one process and no
// later one. gone is that the pid is nobody's, or an ended process's; then, as when it can't be told, there
// is an error. It is told on Windows; elsewhere it is errors.ErrUnsupported, and core/crew reads the
// system's own table. app gives it to core/crew (crew.ProcMade), which imports nothing of AutoDoc's.
func Made(pid int) (at string, gone bool, err error) { return made(pid) }

// Parent is the process that started pid's, 0 when there is none or it has ended, and the name of pid's own
// program (opencode.exe): the name also beside an error about the parent, when it could be read. As Made, it
// is told on Windows, for core/crew (crew.ProcParent), and is errors.ErrUnsupported elsewhere.
func Parent(pid int) (parent int, name string, err error) { return parentOf(pid) }

// Command is pid's command line, split into its words: told where Parent is (crew.ProcCommand).
func Command(pid int) ([]string, error) { return commandOf(pid) }

// Tree is a process started as the root of a tree of its own (StartTree), and every process it
// starts in turn: one Stop ends them all.
type Tree struct {
	cmd *exec.Cmd
	// alone is why the tree is the root alone, nil while it holds the whole tree: Windows refused
	// the job (Contained)
	alone error
	os    osTree // the per-OS part: nothing on Unix, where the group is the root's pid; the job on Windows
}

// StartTree starts cmd as the root of a tree of its own: on Unix a process group, on Windows a job
// object, which also ends what is left of the tree when it is closed, or when this process ends.
// Every process cmd starts is in the tree from its start: on Windows cmd runs only once it is in
// the job. A job Windows refuses (one that encloses this process may forbid it) leaves cmd running
// on its own, as Contained says. The caller Waits on cmd, then Closes the tree.
func StartTree(cmd *exec.Cmd) (*Tree, error) { return startTree(cmd) }

// Stop ends the tree. On Unix it asks, SIGTERM to the group, and kill sends SIGKILL. Windows has no
// ask a process without a console can be sent: either ends the tree (its job terminated, or the
// root alone when it is not contained). It is for one goroutine at a time, as Close is.
func (t *Tree) Stop(kill bool) {
	if t != nil && t.cmd.Process != nil {
		t.stop(kill)
	}
}

// Contained is nil when the tree holds every process the root starts, or why it holds the root
// alone.
func (t *Tree) Contained() error {
	if t == nil {
		return nil
	}
	return t.alone
}

// Close lets the tree go once its root has been waited on. On Windows it closes the job, which ends
// whatever of the tree is left; on Unix what is left lives on, as a process whose group was never
// signalled does.
func (t *Tree) Close() {
	if t != nil {
		t.close()
	}
}
