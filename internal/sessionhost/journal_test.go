package sessionhost

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
)

func (d *played) kept() (out []string) { d.set(func() { out = slices.Clone(d.history) }); return }

// TestWhatHappensInASessionIsReported: each thing once and in order, though the daemon is away for a
// while, is older, or loses an answer; and the file goes once the daemon has it all.
func TestWhatHappensInASessionIsReported(t *testing.T) {
	d := newPlayed()
	path := filepath.Join(t.TempDir(), "s1.events")
	proc, _ := crew.ProcRef(os.Getpid())
	s := newStage(t, Options{Daemon: d, Scope: keptScope, Proc: proc, Journal: path})
	s.h.crew.mu.Lock()
	s.h.crew.again = 1
	s.h.crew.mu.Unlock()
	w := s.window(false, nil)
	s.until("the crew held", func() bool { return w.Crew().State == CrewHeld })
	if got := d.kept(); len(got) != 0 {
		t.Errorf("a session that nobody has named is reported: %q", got)
	}
	w.Tell(Facts{Name: "handbook, 31 Dec", Workspace: "handbook", WorkspaceUID: "u1"})
	time.Sleep(50 * time.Millisecond)
	if got := d.kept(); len(got) != 0 {
		t.Errorf("an empty session is reported: %q", got)
	}
	w.Tell(Facts{Name: "not its name", Workspace: "handbook", WorkspaceUID: "u1", Used: true})
	want := []string{"made", "attached"}
	same := func() bool { return slices.Equal(d.kept(), want) }
	s.until("the first report", same)

	d.set(func() { d.lose = 1 })
	p := plan
	p.Label, p.Crew = "gold", "x"
	d.down()
	if _, err := w.Open(p); err != nil {
		t.Fatal(err)
	}
	agent := <-s.plays
	_, shell := s.open(w)
	agent.exit(3)
	w.Tell(Facts{Name: "another name", Workspace: "recipes", WorkspaceUID: "u2"})
	s.until("the agent's end noted", func() bool { s.h.log.mu.Lock(); defer s.h.log.mu.Unlock(); return s.h.log.last == 6 })
	d.back()
	want = []string{"made", "attached", "agent_started gold", "terminal_started an agent"}
	s.until("the rest", func() bool { return len(d.kept()) == 6 })
	got := d.kept()
	if !slices.Equal(got[:4], want) || !slices.Contains(got, "agent_ended gold exit 3") || !slices.Contains(got, "workspace_changed recipes") {
		t.Errorf("the daemon has %q", got)
	}
	d.set(func() {
		if d.session["name"] != "handbook, 31 Dec" || d.session["workspace"] != "recipes" || d.session["id"] != "s1" || d.session["product"] != "autodoc" {
			t.Errorf("the session is reported as %v", d.session)
		}
	})
	w.End()
	s.wait("the host's end", s.over)
	if !shell.hungUp() {
		t.Error("the shell runs on")
	}
	got = d.kept()
	if len(got) < 3 || got[len(got)-1] != "ended by the user" || !slices.Contains(got[6:], "terminal_ended an agent exit 129") {
		t.Errorf("at the end the daemon has %q", got)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the file is left")
	}
}

// TestALostCrewIsStillReported: letting the scope go ends the mail, not the history.
func TestALostCrewIsStillReported(t *testing.T) {
	s, d, w := crewStage(t)
	w.Tell(Facts{Name: "n"})
	if err := d.m.LetGo(t.Context(), keptScope, 1); err != nil {
		t.Fatal(err)
	}
	_, _ = w.CrewCall(t.Context(), "crew.register", registering("gold")...)
	s.until("lost", func() bool { return w.Crew().State == CrewLost })
	_, _ = s.open(w)
	s.until("what happens after it", func() bool { return slices.Contains(d.kept(), "terminal_started an agent") })
}

// TestWhatIsLeftIsReportedLater: by the next window, once, from the file of a process that is gone; a
// daemon that fails leaves the file, one that runs is left alone, and a line cut short ends the file.
func TestWhatIsLeftIsReportedLater(t *testing.T) {
	dir, err := os.MkdirTemp("", "sh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(Folder(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	d := newPlayed()
	d.refuse = true
	leave := func(id string, told bool) string {
		j := newJournal(journalPath(dir, id), record{ID: id, Product: "autodoc", Created: 1})
		j.add("made", "", "")
		if told {
			j.tell(Facts{Name: id})
		}
		j.add("agent_started", "gold", "")
		return j.path
	}
	left, untold := leave("gone1", true), leave("gone2", false)
	f, err := os.OpenFile(left, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"event":{"no":3,"at":5,"wh`) // the store is written after it
	_ = f.Close()
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	if err := ReportLeft(t.Context(), dir, d); err == nil || !strings.Contains(err.Error(), "gone1") || !exists(left) {
		t.Errorf("with a daemon that fails: %v, the file there %v", err, exists(left))
	}
	d.set(func() { d.refuse = false })
	for range 2 {
		if err := ReportLeft(t.Context(), dir, d); err != nil {
			t.Error(err)
		}
	}
	if got := d.kept(); !slices.Equal(got, []string{"made", "agent_started gold"}) || exists(left) || exists(untold) {
		t.Errorf("the daemon has %q; the files are there: %v, %v", got, exists(left), exists(untold))
	}
}

// TestWhatIsLeftGoesToItsOwnStore: the file of a session that one store's daemon was told of is sent to
// no other store's, and waits there; and a connection that is made anew meanwhile is sent nothing. A file
// of no store yet is the first one's, also when that one's answer is lost.
func TestWhatIsLeftGoesToItsOwnStore(t *testing.T) {
	d := newPlayed()
	dir, err := os.MkdirTemp("", "sh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(Folder(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	proc, _ := crew.ProcRef(os.Getpid())
	path := journalPath(dir, "s1")
	s := newStage(t, Options{Daemon: d, Scope: keptScope, Proc: proc, Journal: path})
	w := s.window(false, nil)
	s.until("the crew held", func() bool { return w.Crew().State == CrewHeld })
	w.Tell(Facts{Name: "mine", Used: true})
	s.until("the first report", func() bool { return len(d.kept()) == 2 })
	kept, err := os.ReadFile(path) // as a process that is killed now leaves it
	if err != nil {
		t.Fatal(err)
	}
	w.End()
	s.wait("the host's end", s.over)
	d.set(func() { d.history, d.last = nil, 0 })

	other := newPlayed()
	other.store = "store-2"
	exists := func() bool { _, err := os.Stat(path); return err == nil }
	if err := os.WriteFile(path, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	// its process listens no more, and lives: it is ending, and writes its last events still
	if err := ReportLeft(t.Context(), dir, d); err != nil || len(d.kept()) != 0 || !exists() {
		t.Errorf("while its process lives: %q, %v; the file is there: %v", d.kept(), err, exists())
	}
	gone := exec.Command(os.Args[0], "-test.run=^$")
	if err := gone.Start(); err != nil {
		t.Fatal(err)
	}
	dead, err := crew.ProcRef(gone.Process.Pid)
	_ = gone.Wait()
	if err != nil {
		t.Skipf("no process can be named here: %v", err)
	}
	kept = bytes.ReplaceAll(kept, []byte(proc), []byte(dead))
	if err := os.WriteFile(path, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ReportLeft(t.Context(), dir, other); err != nil || len(other.kept()) != 0 || !exists() {
		t.Errorf("another store's daemon has %q, %v; the file is there: %v", other.kept(), err, exists())
	}
	d.set(func() { d.moved = true })
	if err := ReportLeft(t.Context(), dir, d); err == nil || len(d.kept()) != 0 || !exists() {
		t.Errorf("on a connection made anew it has %q, %v; the file is there: %v", d.kept(), err, exists())
	}
	d.set(func() { d.moved = false })
	if err := ReportLeft(t.Context(), dir, d); err != nil || len(d.kept()) != 2 || exists() {
		t.Errorf("its own has %q, %v; the file is there: %v", d.kept(), err, exists())
	}

	path = journalPath(dir, "s2")
	j := newJournal(path, record{ID: "s2", Product: "autodoc", Created: 1})
	j.tell(Facts{Name: "never met one", Used: true})
	j.add("made", "", "")
	other.set(func() { other.lose = 1 })
	if err := ReportLeft(t.Context(), dir, other); err == nil || !exists() {
		t.Errorf("with a lost answer: %v; the file is there: %v", err, exists())
	}
	d.set(func() { d.history, d.last = nil, 0 })
	if err := ReportLeft(t.Context(), dir, d); err != nil || len(d.kept()) != 0 || !exists() {
		t.Errorf("then another store has %q, %v; the file is there: %v", d.kept(), err, exists())
	}
	if err := ReportLeft(t.Context(), dir, other); err != nil || exists() || !slices.Equal(other.kept(), []string{"made"}) {
		t.Errorf("the first has %q, %v; the file is there: %v", other.kept(), err, exists())
	}
}

// TestEmptyLogsOfSessionsThatAreGone are removed; one with something in it stays, and one just made.
func TestEmptyLogsOfSessionsThatAreGone(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(Folder(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	for id, text := range map[string]string{"empty": "", "said": "why", "new": ""} {
		if err := os.WriteFile(logPath(dir, id), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if id != "new" {
			if err := os.Chtimes(logPath(dir, id), old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := ReportLeft(t.Context(), dir, newPlayed()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"empty": false, "said": true, "new": true} {
		if _, err := os.Stat(logPath(dir, id)); (err == nil) != want {
			t.Errorf("the log %s is there: %v", id, err == nil)
		}
	}
}

// TestAnEmptySessionLeavesNoFile when it ends: the daemon is told nothing of it.
func TestAnEmptySessionLeavesNoFile(t *testing.T) {
	d := newPlayed()
	path := filepath.Join(t.TempDir(), "s1.events")
	proc, _ := crew.ProcRef(os.Getpid())
	s := newStage(t, Options{Daemon: d, Scope: keptScope, Proc: proc, Journal: path})
	w := s.window(false, nil)
	s.until("the crew held", func() bool { return w.Crew().State == CrewHeld })
	w.Tell(Facts{Name: "handbook, 31 Dec", Workspace: "handbook"})
	w.End()
	s.wait("the host's end", s.over)
	if _, err := os.Stat(path); err == nil || len(d.kept()) != 0 {
		t.Errorf("a file is left: %v; the daemon has %q", err == nil, d.kept())
	}
}

// TestTheSessionOfAFolder is the live one that was used last there, whatever the daemon knows; none that is
// over, is elsewhere, or is empty.
func TestTheSessionOfAFolder(t *testing.T) {
	dir, err := os.MkdirTemp("", "sh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(Folder(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id, folder string
		used, live bool
	}{{"s1", "/src/a", true, true}, {"s2", "/src/a", true, true}, {"s3", "/src/a", true, false}, {"s4", "/src/b", true, true}, {"s5", "/src/a", false, true}} {
		j := newJournal(journalPath(dir, c.id), record{ID: c.id, Product: "p", Created: 1})
		j.tell(Facts{Name: c.id, Folder: c.folder, Used: c.used})
		j.add("attached", "", "")
		time.Sleep(time.Millisecond) // the events of two sessions have times of their own
		if c.live {
			ln, err := ipc.Listen(address(dir, c.id), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ln.Close() })
			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					_ = c.Close()
				}
			}()
		}
	}
	for folder, want := range map[string]string{"/src/a": "s2", "/src/b": "s4", "/src/c": ""} {
		if got := LiveIn(t.Context(), dir, folder); got != want {
			t.Errorf("%s: %q, want %q", folder, got, want)
		}
	}
}
