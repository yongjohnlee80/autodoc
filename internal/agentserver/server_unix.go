//go:build unix

package agentserver

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// CanRun says the window can run a crew agent's own server (a Codex agent's
// app-server): here, in a process group of its own (Start).
const CanRun = true

const (
	// stopWait is how long a stopped server's group has to end after SIGTERM before SIGKILL.
	stopWait = 3 * time.Second
	// poll is how often a server's socket, or a stale server's end, is looked for.
	poll = 50 * time.Millisecond
)

// Server is one running agent server.
type Server struct {
	Cmd     *exec.Cmd
	pidFile string
	done    chan struct{} // closed once the process has ended
	once    sync.Once
}

// Start starts p in dir with environ, a stale server of the folder stopped first, and
// waits for socket; on any failure nothing is left running.
func Start(p Plan, dir string, environ []string) (*Server, error) {
	argv, socket, ready := p.Argv, p.Socket, p.Ready
	if len(argv) == 0 || socket == "" {
		return nil, errors.New("crew setup gave a server with no command or no socket")
	}
	pidFile := filepath.Join(dir, PidFile)
	stopStale(filepath.Join(dir, LegacyPidFile), socket)
	stopStale(pidFile, socket)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, environ
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // its own group: stopped whole, never the window's
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("the agent's server (%s): %w", argv[0], err)
	}
	s := &Server{Cmd: cmd, pidFile: pidFile, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(s.done) }()
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		s.Stop()
		return nil, fmt.Errorf("the agent's server's pid file: %w", err)
	}
	deadline := time.Now().Add(ready)
	for {
		if _, err := os.Stat(socket); err == nil {
			return s, nil
		}
		select {
		case <-s.done:
			s.Stop()
			return nil, fmt.Errorf("the agent's server (%s) ended before it listened on %s", argv[0], socket)
		// NOTE: can't announce: a server says nothing when it listens, so its socket is looked for
		// every poll, until ready (the seams' serverReady, a named deadline).
		case <-time.After(poll):
		}
		if time.Now().After(deadline) {
			s.Stop()
			return nil, fmt.Errorf("the agent's server (%s) didn't listen on %s within %s", argv[0], socket, ready)
		}
	}
}

// Stop ends the server's group (SIGTERM, then SIGKILL after stopWait, and SIGKILL to what is
// left of the group once its leader has ended) and removes its pid file; it is safe to call again.
func (s *Server) Stop() {
	s.once.Do(func() {
		pgid := s.Cmd.Process.Pid
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		select {
		case <-s.done:
		// NOTE: a grace period: a server that doesn't end on SIGTERM within stopWait is killed.
		case <-time.After(stopWait):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			<-s.done
		}
		// the leader's end isn't its group's: a child that outlived the SIGTERM is killed too
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		_ = os.Remove(s.pidFile)
	})
}

// stopStale stops the server a window that died left in the folder: the pid in pidFile, when
// that process's command line still names socket (a pid reused by anything else is left alone).
func stopStale(pidFile, socket string) {
	b, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		_ = os.Remove(pidFile)
		return
	}
	cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err == nil && strings.Contains(string(cmdline), socket) {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		// NOTE: can't announce: another window's process ends without telling this one, so its end
		// is looked for every poll, for the grace period stopWait, then it is killed.
		tick := time.NewTicker(poll)
		for end := time.Now().Add(stopWait); time.Now().Before(end) && syscall.Kill(pid, 0) == nil; {
			<-tick.C
		}
		tick.Stop()
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = os.Remove(pidFile)
}

// bound is the agent CLI's process bound to its server: the CLI's end stops the server, and
// the server's end closes the CLI's terminal, so the CLI ends (and its session with it).
type bound struct {
	Process
	server *Server
}

// Bind is proc, bound to its server.
func Bind(proc Process, s *Server) Process {
	b := &bound{Process: proc, server: s}
	go func() { <-s.done; _ = proc.Close() }()
	return b
}

func (b *bound) Wait() (int, error) {
	code, err := b.Process.Wait()
	b.server.Stop()
	return code, err
}
