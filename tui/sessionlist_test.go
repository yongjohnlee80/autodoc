package tui

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/worksession"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
)

// TestTheListOfSessions: the live ones first, each with what happened in it; Rename keeps the name; one
// that is over isn't opened; and Open on a live one quits, to start again in it.
func TestTheListOfSessions(t *testing.T) {
	db, err := openDaemonStoreAt(t, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	at := func(h int) int64 { return time.Date(2026, 3, 2, h, 0, 0, 0, time.Local).UnixNano() }
	for _, s := range []struct {
		id, name string
		made     int
		events   []store.WorkEvent
	}{
		{"aaaa", "kitchen", 9, []store.WorkEvent{{No: 1, At: at(9), What: store.WorkMade}, {No: 2, At: at(10), What: "agent_started", Who: "scribe"}, {No: 3, At: at(11), What: "later_word", Who: "x"}}},
		{"bbbb", "garden", 12, []store.WorkEvent{{No: 1, At: at(12), What: store.WorkMade}, {No: 2, At: at(13), What: store.WorkOver, Detail: "asked"}}},
	} {
		w := store.WorkSession{ID: s.id, Product: agents.HostProduct, Name: s.name, Workspace: "kb", Scope: "autodoc:session-" + s.id, Proc: "1:1", Created: at(s.made), LastAttached: at(s.made)}
		if _, err := db.ReportWorkSession(context.Background(), w, s.events); err != nil {
			t.Fatal(err)
		}
	}
	d := startDaemonWith(t, "", map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{modules: []module.Module{worksession.New(db, func(string) bool { return false })}})
	r := attached(t, d)
	run := func(cmd string, args ...any) {
		t.Helper()
		onLoop(r, func() bool {
			l := r.h.sessionList
			switch cmd {
			case "start":
				l.atStart()
			case "open":
				l.open()
			case "show":
				l.show(args[0].(int))
			case "enter":
				l.enter(args[0].(int))
			case "rename":
				l.rename(args[0].(int))
			case "named":
				l.named(args[0].(string))
			}
			return true
		})
	}
	sees := func(what string, texts ...string) {
		t.Helper()
		r.waitWithin(t, what, daemonWait, func() bool {
			s := r.s.String()
			for _, x := range texts {
				if !strings.Contains(s, x) {
					return false
				}
			}
			return true
		})
	}
	run("start")
	sees("the question at the start", "Open a session", "kitchen", "+ A new session")
	if strings.Contains(r.s.String(), "garden") {
		t.Error("one that is over is offered")
	}
	run("enter", 1)
	r.waitWithin(t, "the list gone", daemonWait, func() bool { return !strings.Contains(r.s.String(), "Open a session") })
	run("open")
	sees("the list, and the first one's history", "kitchen", "garden", "2026-03-02 10:00  agent started: scribe", "later word x")
	if s := r.s.String(); strings.Index(s, "kitchen") > strings.Index(s, "garden") {
		t.Error("the live one isn't first")
	}
	run("show", 1)
	sees("the other's history", "2026-03-02 13:00  session ended asked")
	run("enter", 1)
	sees("how to open one that is over", "Open this session again?", "garden is over")
	r.keys(t, decltest.Type("c")...)
	r.waitWithin(t, "the question gone", daemonWait, func() bool { return !strings.Contains(r.s.String(), "Open this session again?") })
	run("rename", 0)
	sees("the question for a name", "Rename this session")
	run("named", "  pantry ")
	sees("the new name", "pantry")
	if w, _, err := db.WorkSession(context.Background(), "aaaa"); err != nil || w.Name != "pantry" {
		t.Errorf("the store has %q, %v", w.Name, err)
	}
	run("enter", 0)
	select {
	case <-r.s.Quit():
	case <-time.After(daemonWait):
		t.Fatalf("it doesn't quit:\n%s", r.s)
	}
	var in RelaunchIn
	if err := r.h.relaunched(); !errors.As(err, &in) || in.Session != "aaaa" || !errors.Is(err, ErrRelaunch) {
		t.Errorf("it is to start again as %v", err)
	}
}
