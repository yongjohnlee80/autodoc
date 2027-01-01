package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/proctree"
	"github.com/yongjohnlee80/autodoc/tui"
)

// RELAUNCH — About's Update, then Restart now
// (docs/decisions/install.md#abouts-update-and-the-restart): the UI has quit with tui.ErrRelaunch,
// and the binary at this program's path, which the update script replaced, starts in this process's
// place with the same arguments and environment. On Linux the path is read back as it is now
// (os.Executable drops /proc's " (deleted)"), so it's the new binary. On Windows the script moved the
// running binary aside, and this process's path names the new one.

// execProgram replaces this process; tests stand in for it.
var execProgram = proctree.Replace

// afterRun is what a UI's run ends with: its error, unless it asked to relaunch. dir is where the log of a
// relaunch that went wrong goes, "" for AutoDoc's own (noteRelaunch).
func afterRun(err error, dir string) error { return afterRunOf(tui.EnvSessionNext, err, dir) }

// afterRunOf is afterRun for the program whose next session is told in the variable next.
func afterRunOf(next string, err error, dir string) error {
	if !errors.Is(err, tui.ErrRelaunch) {
		return err
	}
	exe, xerr := os.Executable()
	if xerr != nil {
		return fmt.Errorf("starting the updated AutoDoc: %w", xerr)
	}
	env := os.Environ()
	var in tui.RelaunchIn
	if errors.As(err, &in) { // the arguments may name another session, or a new one
		env = append(env, next+"="+in.Next())
	}
	if xerr := execProgram(exe, os.Args, env, func(e proctree.Ended) { noteRelaunch(dir, e, time.Now()) }); xerr != nil {
		noteRelaunch(dir, proctree.Ended{Path: exe, Err: xerr}, time.Now()) // the window has gone, and stderr may have no reader
		return fmt.Errorf("starting the updated AutoDoc (%s): %w", exe, xerr)
	}
	return nil // not reached: exec replaced the process
}

// relaunchLogName is where the process that waits for a relaunched AutoDoc says that it did not start, or
// ended early: whoever asked for it has gone, and a window has nobody who reads its standard error.
const relaunchLogName = "relaunch.log"

// relaunchEarly is how soon an end is an early one: whoever quits that fast costs the log a line.
const relaunchEarly = 10 * time.Second

// maxRelaunchLog is the size at which the log is begun afresh.
const maxRelaunchLog = 64 << 10

// noteRelaunch writes e into the log in dir, or with none in AutoDoc's own folder, when it is worth it: the
// program did not start, failed, or ended early. A log that can't be written has nobody to tell.
func noteRelaunch(dir string, e proctree.Ended, now time.Time) {
	var what string
	switch {
	case e.Err != nil:
		what = "did not start: " + e.Err.Error()
	case e.Code != 0 || e.Ran < relaunchEarly:
		what = fmt.Sprintf("process %d ended after %v with code %d (%#x)", e.Pid, e.Ran.Round(time.Millisecond), e.Code, uint32(e.Code))
	default:
		return
	}
	if dir == "" {
		own, err := startupLogPath()
		if err != nil {
			return
		}
		dir = filepath.Dir(own)
	}
	path, flag := filepath.Join(dir, relaunchLogName), os.O_APPEND
	if st, err := os.Stat(path); err == nil && st.Size() > maxRelaunchLog {
		flag = os.O_TRUNC
	}
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|flag, 0o600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(f, "%s relaunched %s: %s\n", now.UTC().Format(time.RFC3339), e.Path, what)
	_ = f.Close()
}
