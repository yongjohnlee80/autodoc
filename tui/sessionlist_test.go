package tui

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/crew/crewtest"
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

// TestWhatIsOpenIsKeptWithItsSession: a new session made from one that is over opens all its files, each
// in a buffer of its own, shows the one that was shown, and keeps them as its own from then on.
func TestWhatIsOpenIsKeptWithItsSession(t *testing.T) {
	db, err := openDaemonStoreAt(t, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	put := func(id string) {
		w := store.WorkSession{ID: id, Product: agents.HostProduct, Name: id, Workspace: "kb", Scope: "autodoc:session-" + id, Proc: "1:1", Created: 1, LastAttached: 1}
		if _, err := db.ReportWorkSession(context.Background(), w, []store.WorkEvent{{No: 1, At: 1, What: store.WorkMade}}); err != nil {
			t.Fatal(err)
		}
	}
	const was = `{"files":[{"ws":"kb","path":"a.md"},{"ws":"kb","path":"b.md"},{"ws":"kb","path":"gone.md"},{"ws":"kb","path":"c.md"}],"shown":1,"agents":["nobody"]}`
	put("before")
	put("trial") // the window's own (heldSession)
	if err := db.LayWorkSession(context.Background(), "before", was); err != nil {
		t.Fatal(err)
	}
	sock := make(chan string, 1)
	session, _ := heldSession(t, sock)
	work := session()
	work.from = sessionFrom{id: "before", agents: true}
	m := crew.New(crewtest.NewMem(time.Now))
	d, r, _ := runSetupTUIOn(t, agentsFolder(t), nil, "", nil, Options{seams: seamsWithEnv(t, nil, "PATH="+programsPath()), work: work},
		map[string][]string{"kb": {"a.md", "text a\n", "b.md", "text b\n", "c.md", "text c\n"}},
		daemonOpts{crew: m, ids: true, modules: []module.Module{worksession.New(db, func(string) bool { return false })}})
	onLoop(r, func() bool { r.h.layoutEvery = 20 * time.Millisecond; return true })
	sock <- d.sock
	r.waitWithin(t, "all its files, the shown one shown", daemonWait, func() (ok bool) {
		onLoop(r, func() bool {
			l := r.h.layout()
			ok = len(l.Files) == 3 && l.Shown == 1 && r.h.file.path == "b.md" && strings.Contains(r.h.core.Value(), "text b")
			return true
		})
		return ok
	})
	r.waitWithin(t, "that an agent without a profile isn't started", daemonWait, func() bool { return strings.Contains(r.s.String(), "nobody has no agent profile") })
	r.waitWithin(t, "its own layout", daemonWait, func() bool {
		w, _, err := db.WorkSession(context.Background(), "trial")
		return err == nil && strings.Contains(w.Layout, "c.md") && !strings.Contains(w.Layout, "gone.md") && !strings.Contains(w.Layout, "nobody")
	})
}

// TestALayoutWhoseOneFileIsGone doesn't ask for it at every return; and files of a workspace that has
// another name by now are found by who it is.
func TestALayoutWhoseOneFileIsGone(t *testing.T) {
	d := startDaemonWith(t, "", map[string][]string{"kb": {"a.md", "text a\n", "b.md", "text b\n"}}, daemonOpts{ids: true})
	r := attached(t, d)
	// b.md is there: under its workspace's name of now, it would be found
	files := func() []layoutFile { return onLoop(r, func() []layoutFile { return r.h.layout().Files }) }
	onLoop(r, func() bool {
		r.h.openLayout(sessionLayout{Files: []layoutFile{{WS: "kb", Path: "gone.md"}}}, false)
		return true
	})
	r.waitWithin(t, "nothing left to come", daemonWait, func() bool { return len(files()) == 0 })
	uid := onLoop(r, func() string { return r.h.uidOf("kb") })
	if uid == "" {
		t.Fatal("the workspace has no uid: this shows nothing")
	}
	onLoop(r, func() bool {
		r.h.openLayout(sessionLayout{Files: []layoutFile{{WS: "its old name", UID: uid, Path: "a.md"}, {WS: "kb", UID: "another", Path: "b.md"}}}, false)
		return true
	})
	r.waitWithin(t, "the file by its workspace's uid", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.file.path == "a.md" && r.h.file.ws == "kb" })
	})
	time.Sleep(100 * time.Millisecond) // b.md, if it is asked for, is read by then
	if got := files(); len(got) != 1 || got[0].UID != uid {
		t.Errorf("the layout is %+v", got)
	}
}

// TestAFileASessionBringsBackTakesNoKeyboard: it loads after the agent has its tab, and the user may be typing to
// that already. One that the user opens takes the keyboard to the page, as ever.
func TestAFileASessionBringsBackTakesNoKeyboard(t *testing.T) {
	agent, _ := recordingAgent(t, true)
	_, r, _ := runSetupTUIIn(t, t.TempDir(), []agents.AgentProfile{{Name: "one", Command: agents.ShellQuote(agent), Codename: "one"}}, "one", nil, Options{},
		map[string][]string{"kb": {"a.md", "a\n", "b.md", "b\n"}})
	onLoop(r, func() bool { r.h.agents.ToggleAgent(); return true })
	r.waitWithin(t, "one running, with the keyboard", agentStartWait, func() bool {
		return onLoop(r, func() bool { return r.h.agents.Snapshot().Running == "one" }) && r.focused("agentView")
	})
	shows := func(path string) bool {
		return onLoop(r, func() bool { return r.h.file.open && r.h.file.path == path })
	}
	shown := func() bool { return shows("a.md") }
	onLoop(r, func() bool {
		r.h.openLayout(sessionLayout{Files: []layoutFile{{WS: "kb", Path: "a.md"}}}, false)
		return true
	})
	r.waitWithin(t, "a.md back", daemonWait, shown)
	if !r.focused("agentView") {
		t.Error("the page took the keyboard from the agent")
	}
	onLoop(r, func() bool { r.h.file.dirty = false; r.h.closeFile(); core{r.h}.OpenRef("kb", "a.md"); return true })
	r.waitWithin(t, "a.md opened by the user, with the keyboard", daemonWait, func() bool { return shown() && !r.focused("agentView") })
	onLoop(r, func() bool { // the user opens another file in the tab whose own is still on its way
		r.h.file.dirty = false
		r.h.closeFile()
		r.h.openLayout(sessionLayout{Files: []layoutFile{{WS: "kb", Path: "a.md"}}}, false)
		r.h.openDrawer("agent")
		r.h.loadInto(r.h.active, "kb", "b.md", nil, false, nil)
		return true
	})
	r.waitWithin(t, "b.md opened by the user, with the keyboard", daemonWait, func() bool { return shows("b.md") && !r.focused("agentView") })
}
