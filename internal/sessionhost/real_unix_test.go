//go:build unix

package sessionhost

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/agentserver"
	"github.com/yongjohnlee80/golib/tui/pty"
)

// real is a stage whose programs are real ones, on pseudo-terminals.
func real(t *testing.T) *stage {
	return newStage(t, Options{start: func(c pty.Cmd) (program, error) { return pty.Start(c) }})
}

func shell(t *testing.T, script string) Plan {
	return Plan{Label: "sh", Path: "/bin/sh", Args: []string{"-c", script}, Env: []string{"PATH=/usr/bin:/bin", "ONLY=this"}, Dir: t.TempDir(), Rows: 10, Cols: 60}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func pidIn(t *testing.T, s *stage, file string) int {
	t.Helper()
	pid := 0
	s.until(file, func() bool {
		b, _ := os.ReadFile(file)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return pid > 0
	})
	return pid
}

// TestEndLeavesNothingBehind: not a program, nor what it started, one that ignores the hang-up too.
func TestEndLeavesNothingBehind(t *testing.T) {
	s := real(t)
	w := s.window(false, nil)
	dir := t.TempDir()
	var pids []int
	for i, script := range []string{
		"sleep 1000 & echo $! > " + dir + "/child0; echo $$ > " + dir + "/self0; wait",
		"trap '' HUP TERM; sleep 1000 & echo $! > " + dir + "/child1; echo $$ > " + dir + "/self1; while :; do sleep 1; done",
	} {
		if _, err := w.Open(shell(t, script)); err != nil {
			t.Fatal(err)
		}
		for _, who := range []string{"child", "self"} {
			pids = append(pids, pidIn(t, s, filepath.Join(dir, who+strconv.Itoa(i))))
		}
	}
	for _, pid := range pids {
		if !alive(pid) {
			t.Fatalf("%d is not there to begin with", pid)
		}
	}
	w.End()
	s.wait("the host's end", s.over)
	for _, pid := range pids {
		s.until("the end of "+strconv.Itoa(pid), func() bool { return !alive(pid) })
	}
}

// TestEndAfterAClose: a program that ignores the hang-up is over before the host is, though its
// terminal was closed a moment before the session's end.
func TestEndAfterAClose(t *testing.T) {
	s := real(t)
	w := s.window(false, nil)
	file := filepath.Join(t.TempDir(), "self")
	m, err := w.Open(shell(t, "trap '' HUP TERM; echo $$ > "+file+"; while :; do sleep 1; done"))
	if err != nil {
		t.Fatal(err)
	}
	pid := pidIn(t, s, file)
	_ = m.Close()
	s.until("the terminal closed", func() bool { return s.keeps(m.ID()) == "none" })
	w.End()
	s.wait("the host's end", s.over)
	if alive(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Error("the program outlives its host")
	}
}

// TestARealProgramAcrossTwoWindows: its size, what it is typed, its environment and no other, and its
// code, with a change of windows in the middle.
func TestARealProgramAcrossTwoWindows(t *testing.T) {
	t.Setenv("SECRET_OF_THE_HOST", "not for programs")
	s := real(t)
	w := s.window(false, nil)
	m, err := w.Open(shell(t, `env | grep -c SECRET; echo "[$ONLY]"; read a; stty size; read b; echo "got $a $b"; exit 5`))
	if err != nil {
		t.Fatal(err)
	}
	seen := watching(m)
	s.until("its environment", func() bool { return strings.Contains(seen.shows(), "[this]") })
	if !strings.HasPrefix(seen.shows(), "0") {
		t.Errorf("the host's environment reached it: %q", seen.shows())
	}
	_ = m.Resize(12, 77)
	s.h.mu.Lock()
	kept := s.h.terminals[m.ID()]
	s.h.mu.Unlock()
	s.until("the new size", func() bool { // it is no part of what is typed, and may come after
		kept.mu.Lock()
		defer kept.mu.Unlock()
		rows, cols := kept.scr.Size()
		return rows == 12 && cols == 77
	})
	_, _ = m.Write([]byte("one\r"))
	s.until("its size", func() bool { return strings.Contains(seen.shows(), "12 77") })
	w.Leave()
	s.until("the host without a window", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return s.h.at == nil })
	w = s.window(false, nil)
	m = w.Show(m.ID())
	seen = watching(m)
	_, _ = m.Write([]byte("two\r"))
	if code, err := m.Wait(); code != 5 || err != nil {
		t.Errorf("it ended with %d, %v", code, err)
	}
	s.wait("the last frame", seen.end)
	if !strings.Contains(seen.shows(), "got one two") {
		t.Errorf("it shows %q", seen.shows())
	}
}

// TestAProgramThatIsNotThere is an error to who asked, and nothing of the session's.
func TestAProgramThatIsNotThere(t *testing.T) {
	s := real(t)
	w := s.window(false, nil)
	if _, err := w.Open(Plan{Path: "/no/such/program", Rows: 5, Cols: 5}); err == nil || !strings.Contains(err.Error(), "no such") {
		t.Errorf("it says %v", err)
	}
	w.Leave()
	s.until("the host without a window", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return s.h.at == nil })
	if ts := s.window(false, nil).Terminals(); len(ts) != 0 {
		t.Errorf("the session has %+v", ts)
	}
}

// TestAnAgentsOwnServer is started before the agent and ended with it: when the agent ends, when its
// terminal is closed, when the session ends; an agent whose server ends first is closed; and one whose
// server doesn't come up is not started.
func TestAnAgentsOwnServer(t *testing.T) {
	plan := func(dir, server, agent string) Plan {
		p := shell(t, agent)
		p.Dir = dir
		p.Server = agentserver.Plan{Argv: []string{"/bin/sh", "-c", server, "sh", dir + "/socket"}, Socket: dir + "/socket", Ready: 5 * time.Second}
		return p
	}
	const listens = `echo $$ > server; echo "[$ONLY]" > environ; touch "$1"; while :; do sleep 0.05; done`
	for name, over := range map[string]func(w *Window, m *Mirror, server int){
		"the agent ends":         func(_ *Window, m *Mirror, _ int) { _, _ = m.Write([]byte("x\r")) },
		"its terminal is closed": func(_ *Window, m *Mirror, _ int) { _ = m.Close() },
		"the session ends":       func(w *Window, _ *Mirror, _ int) { w.End() },
		"the server ends":        func(_ *Window, _ *Mirror, server int) { _ = syscall.Kill(server, syscall.SIGKILL) },
	} {
		t.Run(name, func(t *testing.T) {
			s := real(t)
			w := s.window(false, nil)
			dir := t.TempDir()
			m, err := w.Open(plan(dir, listens, "[ -e socket ] && echo $$ > agent; read a"))
			if err != nil {
				t.Fatal(err)
			}
			agent, server := pidIn(t, s, filepath.Join(dir, "agent")), pidIn(t, s, filepath.Join(dir, "server"))
			if b, _ := os.ReadFile(filepath.Join(dir, "environ")); string(b) != "[this]\n" {
				t.Errorf("the server's environment has %q", b)
			}
			over(w, m, server)
			s.until("the end of both", func() bool { return !alive(agent) && !alive(server) })
		})
	}
	s := real(t)
	w := s.window(false, nil)
	dir := t.TempDir()
	if _, err := w.Open(plan(dir, "exit 3", "touch started")); err == nil {
		t.Error("an agent is started without its server")
	}
	if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
		t.Error("the agent ran")
	}
}
