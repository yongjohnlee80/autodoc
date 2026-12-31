package sessionhost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/crew"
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
	_, _ = f.WriteString(`{"event":{"no":3,"at":5,"wh`)
	_ = f.Close()
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	if err := ReportLeft(t.Context(), dir, d.Call); err == nil || !strings.Contains(err.Error(), "gone1") || !exists(left) {
		t.Errorf("with a daemon that fails: %v, the file there %v", err, exists(left))
	}
	d.set(func() { d.refuse = false })
	for range 2 {
		if err := ReportLeft(t.Context(), dir, d.Call); err != nil {
			t.Error(err)
		}
	}
	if got := d.kept(); !slices.Equal(got, []string{"made", "agent_started gold"}) || exists(left) || exists(untold) {
		t.Errorf("the daemon has %q; the files are there: %v, %v", got, exists(left), exists(untold))
	}
}
