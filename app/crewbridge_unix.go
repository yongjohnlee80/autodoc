//go:build unix

package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The detached bridge's word that it is up (docs/decisions/crew.md#wakers-and-the-wake-scheduler).
const (
	// bridgeUpEnv tells the detached bridge that its launcher waits for its word, on bridgeUpFD.
	bridgeUpEnv = "AUTODOC_BRIDGE_UP"
	bridgeUpFD  = 3 // the first of exec.Cmd's ExtraFiles

	// bridgeUpBound is how long a launcher waits for that word, and bridgeTries how many starts it makes
	// in all when the system could not load the bridge.
	bridgeUpBound = 15 * time.Second
	bridgeTries   = 3

	// notLoaded is the exit status of a program whose shared libraries could not be loaded.
	notLoaded = 127
)

// detachBridge starts the bridge argv and env name (bridgeChild), detached: its own session (so the
// agent's tool shell ending does not end it), stdin from /dev/null, stdout and stderr to the
// session's bridge log in dir. It answers the child's pid and the log's path once the child says that
// it is up (bridgeUp): by then the system has loaded it. An agent's tool shell may be a sandbox that
// ends with its command, and a program still being loaded there fails for want of its libraries.
//
// A child that could not be loaded is started again; any that ends before its word is an error, with
// what it wrote to the log. errBridgeRunning is the child's word that another of its session runs.
func detachBridge(dir, kind, session string, argv, env []string) (int, string, error) {
	_, logPath := bridgeFiles(dir, kind, session)
	var err error
	for range bridgeTries {
		var pid int
		if pid, err = startBridge(logPath, argv, env, bridgeUpBound); err == nil {
			return pid, logPath, nil
		}
		if errors.Is(err, errBridgeRunning) {
			break
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != notLoaded {
			break
		}
	}
	return 0, "", err
}

func startBridge(logPath string, argv, env []string, bound time.Duration) (int, error) {
	log, err := os.OpenFile(logPath, os.O_RDWR|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return 0, fmt.Errorf("the bridge's log: %w", err)
	}
	defer log.Close()
	before, err := log.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, fmt.Errorf("the bridge's log: %w", err)
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		return 0, err
	}
	defer null.Close()
	word, says, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer word.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(env[:len(env):len(env)], bridgeUpEnv+"=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, log, log
	cmd.ExtraFiles = []*os.File{says}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	says.Close() // the child's alone, so its end is read here
	if err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	said := make([]byte, 1)
	if err = word.SetReadDeadline(time.Now().Add(bound)); err == nil {
		_, err = word.Read(said)
	}
	switch {
	case err == nil && said[0] == bridgeIsRunning:
		_ = cmd.Wait() // it ends at once
		return 0, errBridgeRunning
	case err == nil:
		_ = cmd.Process.Release() // never waited on: it outlives this process
		return pid, nil
	case errors.Is(err, os.ErrDeadlineExceeded):
		_ = cmd.Process.Release()
		return 0, fmt.Errorf("the bridge (pid %d) has not said within %s that it is up; its log is %s", pid, bound, logPath)
	case !errors.Is(err, io.EOF): // whether it lives isn't known, so it isn't waited for
		_ = cmd.Process.Release()
		return 0, fmt.Errorf("the bridge (pid %d) was started, and can't be heard: %w; its log is %s", pid, err, logPath)
	}
	err = cmd.Wait() // it has closed its end: it is over
	wrote, _ := io.ReadAll(io.NewSectionReader(log, before, 4<<10))
	why := strings.TrimSpace(string(wrote))
	if why == "" {
		why = "its log says nothing"
	}
	if err == nil {
		err = errors.New("it ended")
	}
	return 0, fmt.Errorf("the bridge ended as it started (%w): %s", err, why)
}

// bridgeUp is the detached bridge's word to its launcher, which waits for it: bridgeRuns, or
// bridgeIsRunning. Nothing when nobody waits: the variable isn't set, or descriptor 3 is no pipe, and
// then something of this process's own.
func bridgeUp(word byte) {
	if os.Getenv(bridgeUpEnv) == "" {
		return
	}
	_ = os.Unsetenv(bridgeUpEnv)
	// Looked at by its name, as a File made for it would close it in the end. Where there is no such name
	// (a sandbox's /dev) the word is written all the same: on a descriptor that isn't open it only fails.
	if is, err := os.Stat("/dev/fd/" + strconv.Itoa(bridgeUpFD)); err == nil && is.Mode()&os.ModeNamedPipe == 0 {
		return
	}
	f := os.NewFile(bridgeUpFD, "up")
	_, _ = f.Write([]byte{word})
	_ = f.Close()
}
