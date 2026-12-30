package client

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/proctree"
)

// A DAEMON THAT STANDS BY (docs/decisions/search.md#restarting-the-daemon-as-another-build). A
// restart that promises which protocol will be served cannot check a build and start one later: the
// file at the binary's path may be another by then. So the daemon that will serve is started first.
// It says on its stdout that it serves the protocol, and waits on its stdin, with no socket, store
// or lease taken, until it is told to serve. Only then is the old daemon stopped.

// The words between a daemon that stands by and the process that started it, one line each way.
const (
	StandbyReady = "ready" // the daemon's: it serves the protocol asked for, and waits
	StandbyServe = "serve" // the starter's: serve now. A pipe that closes without it ends the daemon
)

// ExitNotServed is the exit code of a run that does not serve the protocol it was asked for.
const ExitNotServed = 3

// standbyWait bounds how long a daemon started to stand by may take to say it is ready.
const standbyWait = 15 * time.Second

// maxReadyLine bounds the line read from a daemon started to stand by.
const maxReadyLine = 64

// Standby is a daemon that has said it is ready and waits to be told to serve. It ends without
// serving when it is abandoned, and when the process that started it ends.
type Standby struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	logPath string
	ended   chan struct{} // closed once the process has ended

	mu   sync.Mutex
	done bool // released or abandoned
}

// StandByServe starts exe's --serve standing by for protocol serves, detached as SpawnServe's
// daemon is, and answers once it says it is ready. Any other outcome is an error with the process
// ended: one that exited with ExitNotServed is an *exec.ExitError with that code.
func StandByServe(ctx context.Context, exe, configPath, stateDir string, serves int64) (*Standby, error) {
	cmd, f, logPath, err := serveCmd(exe, configPath, stateDir, "--standby", strconv.FormatInt(serves, 10))
	if err != nil {
		return nil, err
	}
	defer f.Close() // the daemon has its own
	cmd.Stdout = nil
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := proctree.StartDetached(cmd); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, standbyWait)
	defer cancel()
	kept := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
	// Read apart: the pipe can outlive the process, held by one it started, so neither its end nor
	// the kill is sure to end the read. The line is bounded: ready is all there is to say.
	type said struct {
		line string
		err  error
	}
	heard := make(chan said, 1)
	go func() {
		line, err := bufio.NewReader(io.LimitReader(out, maxReadyLine)).ReadString('\n')
		heard <- said{line, err}
	}()
	var got said
	select {
	case got = <-heard:
	case <-ctx.Done():
		got.err = ctx.Err()
	}
	if got.err == nil && got.line == StandbyReady+"\n" && kept() {
		s := &Standby{cmd: cmd, in: in, logPath: logPath, ended: make(chan struct{})}
		go func() { _ = cmd.Wait(); close(s.ended) }()
		return s, nil
	}
	if got.line != "" {
		_ = cmd.Process.Kill() // it said something else; one that said nothing is ending by itself
	}
	werr := cmd.Wait()
	kept()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("the backend to start was not ready in time (see %s): %w", logPath, err)
	}
	if werr == nil {
		werr = errors.New("it ended")
	}
	return nil, fmt.Errorf("the backend to start did not get ready (see %s): %w", logPath, werr)
}

// PID is the waiting daemon's process.
func (s *Standby) PID() int64 { return int64(s.cmd.Process.Pid) }

// Release tells the daemon to serve, once, and answers its log's path.
func (s *Standby) Release() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return "", errors.New("the backend that stood by was released or ended already")
	}
	s.done = true
	_, err := io.WriteString(s.in, StandbyServe+"\n")
	if cerr := s.in.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = s.cmd.Process.Kill()
		return "", fmt.Errorf("the backend that stood by has ended (see %s): %w", s.logPath, err)
	}
	return s.logPath, nil
}

// Abandon ends the daemon without it having served, and waits for its process to go. After Release
// it does nothing.
func (s *Standby) Abandon() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return
	}
	s.done = true
	_ = s.in.Close()
	_ = s.cmd.Process.Kill()
	<-s.ended
}
