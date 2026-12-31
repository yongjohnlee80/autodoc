package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/worksession"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
)

// TestAnotherProgramsSessions: a window in a project tells its session the folder, and names it after that,
// with no workspace to enter; its list has the program's own sessions alone, by project; what it says names
// no agents; and a session that is chosen is opened in its folder. What was open comes back.
func TestAnotherProgramsSessions(t *testing.T) {
	db, err := openDaemonStoreAt(t, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	d := startDaemonWith(t, "", map[string][]string{}, daemonOpts{modules: []module.Module{worksession.New(db, func(string) bool { return false })}})
	root := filepath.Join(t.TempDir(), "greeter")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(root, "notes.md")
	if err := os.WriteFile(page, []byte("of the greeter\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := &projectRecord{root: root, chosen: map[string]string{}}
	p := rec.of(t)
	p.Sessions = true
	for _, w := range []store.WorkSession{
		{ID: "aaaa", Product: agents.HostProduct, Name: "kitchen", Workspace: "kb"},
		{ID: "bbbb", Product: p.Name, Name: "the parser", Folder: "/src/parser"},
		{ID: "cccc", Product: p.Name, Name: "long ago", Folder: "/src/lexer"},
	} {
		w.Proc, w.Created, w.LastAttached = "1:1", 1, 1
		events := []store.WorkEvent{{No: 1, At: 1, What: store.WorkMade}}
		if w.ID == "cccc" {
			events = append(events, store.WorkEvent{No: 2, At: 2, What: store.WorkOver, Detail: "asked"})
		}
		if _, err := db.ReportWorkSession(context.Background(), w, events); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.MkdirTemp("", "ws") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(sessionhost.Folder(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	var hosts sync.WaitGroup
	defer hosts.Wait()
	var works []*workSession
	defer func() { // also when a check has failed: a window that has let go starts no other process
		for _, w := range works {
			w.leave()
		}
		_ = sessionhost.End(context.Background(), dir, "mine")
	}()
	start := func(_ context.Context, id string) error {
		ln, err := ipc.Listen(ipc.AddrIn(sessionhost.Folder(dir), id+".sock"), nil)
		if err != nil {
			return err
		}
		s := client.NewSession(d.sock, nil).As(p.Name + "-session")
		h := sessionhost.New(sessionhost.Options{Session: id, Product: p.Name, Daemon: s, NoCrew: true})
		hosts.Add(1)
		go func() { defer hosts.Done(); defer s.Close(); _ = h.Serve(ln) }()
		return nil
	}
	window := func() *running {
		work := &workSession{id: "mine", fresh: true, stateDir: dir, product: p.Name, start: start}
		works = append(works, work)
		r := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{work: work, sessionDir: dir, seams: seamsFor(t)}, p))
		r.waitWithin(t, "attached and laid out", daemonWait, func() bool {
			return onLoop(r, func() bool { w, _ := r.h.work.now(); return w != nil && r.h.layoutAsked })
		})
		return r
	}
	r := window()
	onLoop(r, func() bool { r.h.useSession(); return true })
	var mine store.WorkSession
	r.waitWithin(t, "the session kept", daemonWait, func() bool { mine, _, _ = db.WorkSession(context.Background(), "mine"); return mine.ID != "" })
	if mine.Product != p.Name || mine.Folder != root || !strings.HasPrefix(mine.Name, "greeter, ") || mine.Scope != "" {
		t.Errorf("it is kept as %+v", mine)
	}

	// what a crashed one had not told is told when the daemon is there, for the attachment may come before
	left := `{"session":{"id":"dddd","product":"` + p.Name + `","created":1,"name":"crashed","folder":"/src/crashed"}}
{"event":{"no":1,"at":1,"what":"made"}}
`
	if err := os.WriteFile(filepath.Join(sessionhost.Folder(dir), "dddd.events"), []byte(left), 0o600); err != nil {
		t.Fatal(err)
	}
	onLoop(r, func() bool { r.h.connected = false; r.h.start(); return true })
	r.waitWithin(t, "the crashed one's history told", daemonWait, func() bool {
		w, _, _ := db.WorkSession(context.Background(), "dddd")
		return w.Name == "crashed"
	})

	sees := func(what string, texts ...string) {
		t.Helper()
		r.waitWithin(t, what, daemonWait, func() bool {
			s := r.s.String()
			return !slices.ContainsFunc(texts, func(x string) bool { return !strings.Contains(s, x) })
		})
	}
	if e := onLoop(r, r.h.sessionList.Catalog); strings.Contains(e[0].Help, "agent") {
		t.Errorf("its command says %q", e[0].Help)
	}
	onLoop(r, func() bool { r.h.sessionList.open(); return true })
	sees("the list", "PROJECT", "greeter", "the parser", "parser", "long ago", "lexer")
	if s := r.s.String(); strings.Contains(s, "kitchen") || strings.Contains(s, "WORKSPACE") {
		t.Errorf("it lists AutoDoc's, or by workspace:\n%s", s)
	}
	row := func(id string) int {
		return slices.IndexFunc(r.h.sessionList.rows.All(), func(w store.WorkSession) bool { return w.ID == id })
	}
	onLoop(r, func() bool { r.h.sessionList.enter(row("cccc")); return true })
	sees("how to open one that is over", "long ago is over. A new session opens its files.")
	if strings.Contains(r.s.String(), "agent") {
		t.Errorf("agents are spoken of:\n%s", r.s.String())
	}
	onLoop(r, func() bool { r.h.closeDialog("sessions"); return true })
	if err := start(context.Background(), "bbbb"); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sessionhost.End(context.Background(), dir, "bbbb") }()
	live := `{"session":{"id":"bbbb","product":"` + p.Name + `","created":1,"name":"the parser","folder":"/src/parser"}}
{"event":{"no":1,"at":1,"what":"made"}}
`
	if err := os.WriteFile(filepath.Join(sessionhost.Folder(dir), "bbbb.events"), []byte(live), 0o600); err != nil {
		t.Fatal(err)
	}
	// the user goes to another project: its live session, whatever this window's own is
	onLoop(r, func() bool {
		core{r.h}.ProjectSession("/src/parser", func() { t.Error("the window goes on") })
		return true
	})
	<-r.s.Quit()
	var in RelaunchIn
	if err := r.h.relaunched(); !errors.As(err, &in) || in != (RelaunchIn{Session: "bbbb", Folder: "/src/parser"}) {
		t.Errorf("it starts again as %+v", in)
	}
	r.h.nextSession = ""
	if err := r.h.relaunched(); !errors.As(err, &in) || in != (RelaunchIn{Folder: "/src/parser"}) || ReadNext(in.Next()) != in {
		t.Errorf("with none live there it starts again as %+v", in)
	}
	r.h.nextFolder = ""
	r.h.work.leave()
	r.h.work = &workSession{id: "mine", product: p.Name}
	if err := r.h.relaunched(); !errors.As(err, &in) || in != (RelaunchIn{Session: "mine", Folder: root}) {
		t.Errorf("at an update it starts again as %+v", in)
	}

	// the folder is gone: the next window has no project, and says so; the session stays that folder's
	rec.set(func() { rec.root = "" })
	works = append(works, &workSession{id: "mine", stateDir: dir, product: p.Name, start: start})
	opt := productOptions(Options{sessionDir: dir, seams: seamsFor(t), work: works[1]}, p)
	h := newHost(NewSession(d.sock, nil).As(p.Name).NoOlder(), opt)
	h.folderGone = root
	r2 := &running{h: h, s: decltest.RunWith(t, 100, 30, h.attach, h.options(opt)...)}
	t.Cleanup(h.cancel)
	r2.waitWithin(t, "it is said", daemonWait, func() bool { return r2.said("where the session was, is gone") == 1 })
	if w, _, err := db.WorkSession(context.Background(), "mine"); err != nil || w.Folder != root || !strings.HasPrefix(w.Name, "greeter, ") {
		t.Errorf("it is kept as %+v, %v", w, err)
	}
	// a session that has no project yet takes the one that is opened; one that is live there goes before
	here := make(chan bool, 1)
	onLoop(r2, func() bool {
		r2.h.folderGone = ""
		core{r2.h}.ProjectSession("/src/empty", func() { here <- true })
		return true
	})
	r2.waitWithin(t, "the window goes on", daemonWait, func() bool { return len(here) == 1 })
	onLoop(r2, func() bool {
		r2.h.folderGone = root
		core{r2.h}.ProjectSession("/src/empty", func() { t.Error("one whose folder is gone goes on") })
		return true
	})
	<-r2.s.Quit()
	if err := r2.h.relaunched(); !errors.As(err, &in) || in != (RelaunchIn{Folder: "/src/empty"}) {
		t.Errorf("it starts again as %+v", in)
	}
	r2.h.work.leave()
}
