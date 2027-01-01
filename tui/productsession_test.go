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
	"time"

	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/worksession"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
	"github.com/yongjohnlee80/golib/tui/pty"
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
	always := func() bool { return true }
	asked := make(chan bool, 1)
	onLoop(r, func() bool {
		core{r.h}.ProjectSession("/src/parser", func() bool { asked <- true; return false }, func() { t.Error("the window goes on") })
		return true
	})
	<-asked // and the user chose otherwise meanwhile: the window stays, which the next steps need

	// the question at the start: with one live it is asked; once answered it isn't put back over the program's
	// own dialog; and it isn't asked of a window that has gone on meanwhile
	onLoop(r, func() bool { r.h.sessionUsed = ""; r.h.sessionList.atStart(); return true })
	sees("the question", "Open a session", "the parser")
	onLoop(r, func() bool { core{r.h}.BeneathSession(func() {}); return true })
	sees("the question over what was opened beneath it", "Open a session")
	onLoop(r, func() bool { r.h.closeDialog("sessions"); return true })
	r.waitWithin(t, "it is answered", daemonWait, func() bool { return onLoop(r, func() bool { return !r.h.sessionList.start }) })
	onLoop(r, func() bool { core{r.h}.BeneathSession(func() {}); return true })
	onLoop(r, func() bool { r.h.sessionList.atStart(); r.h.useSession(); return true }) // used while it is asked who is live
	r.waitWithin(t, "the answer", daemonWait, func() bool { return onLoop(r, func() bool { return !r.h.sessionList.unasked }) })
	if onLoop(r, func() bool { return r.h.sessionList.start }) || strings.Contains(r.s.String(), "Open a session") {
		t.Errorf("it is asked again:\n%s", r.s.String())
	}

	// a second window is asked whether to take the session over; left there, it has one of its own
	second := &workSession{id: "mine", stateDir: dir, product: p.Name, start: start}
	works = append(works, second)
	r3 := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{work: second, sessionDir: dir, seams: seamsFor(t)}, p))
	r3.waitWithin(t, "the question whether to take it over", daemonWait, func() bool { return strings.Contains(r3.s.String(), "Leave it there") })
	r3.keys(t, key('l'))
	r3.waitWithin(t, "a session of its own", daemonWait, func() bool {
		return onLoop(r3, func() bool { w, _ := r3.h.work.now(); return w != nil && r3.h.work.ID() != "mine" })
	})
	if !onLoop(r, func() bool { return r.h.ownSession("mine") }) {
		t.Error("the first window has lost its session")
	}
	own := second.ID()
	onLoop(r3, func() bool { r3.h.work.leave(); return true })
	_ = sessionhost.End(context.Background(), dir, own)

	// left there while a try for it is still under way, which then succeeds because the other window has gone:
	// the window has the new one all the same, and the first is free
	hold, wants := &workSession{id: "held", fresh: true, stateDir: dir, product: p.Name, start: start}, &workSession{id: "held", stateDir: dir, product: p.Name, start: start}
	works = append(works, hold, wants)
	if _, err := hold.attached(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() { _, err := wants.attached(context.Background()); got <- err }()
	time.Sleep(200 * time.Millisecond) // it is told that the session is busy, and waits whether the other leaves
	if !wants.another() {
		t.Error("it has the session already")
	}
	hold.leave()
	if err := <-got; err != nil || wants.ID() == "held" {
		t.Errorf("it has %q, %v", wants.ID(), err)
	}
	free := &workSession{id: "held", stateDir: dir, product: p.Name, start: start}
	works = append(works, free)
	if _, err := free.attached(context.Background()); err != nil {
		t.Errorf("the one it gave up isn't free: %v", err)
	}
	if wants.hasRun() {
		t.Error("nothing was started in it")
	}
	run, err := wants.runShell(pty.Cmd{Path: os.Args[0], Args: []string{"-test.run=^$"}}, "shell")
	if err != nil {
		t.Fatal(err)
	}
	if _, _ = run.Wait(); !wants.hasRun() {
		t.Error("a program that has ended was none")
	}
	for _, w := range []*workSession{wants, free} {
		id := w.ID()
		w.leave()
		_ = sessionhost.End(context.Background(), dir, id)
	}

	// the user goes to another project: its live session, whatever this window's own is
	onLoop(r, func() bool {
		core{r.h}.ProjectSession("/src/parser", always, func() { t.Error("the window goes on") })
		return true
	})
	<-r.s.Quit()
	var in RelaunchIn
	if err := r.h.relaunched(); !errors.As(err, &in) || in != (RelaunchIn{Session: "bbbb", Folder: "/src/parser"}) {
		t.Errorf("it starts again as %+v", in)
	}
	r.h.nextSession, r.h.nextFolder = "", ""
	r.h.work.leave()
	r.h.work = &workSession{id: "mine", product: p.Name}
	if err := r.h.relaunched(); !errors.As(err, &in) || in != (RelaunchIn{Session: "mine", Folder: root}) {
		t.Errorf("at an update it starts again as %+v", in)
	}

	// the folder is gone: the next window has no project, and says so; the session stays that folder's
	rec.set(func() { rec.root = "" })
	works = append(works, &workSession{id: "mine", stateDir: dir, product: p.Name, start: start})
	opt := productOptions(Options{sessionDir: dir, seams: seamsFor(t), work: works[len(works)-1]}, p)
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
		core{r2.h}.ProjectSession("/src/empty", always, func() { here <- true })
		return true
	})
	r2.waitWithin(t, "the window goes on", daemonWait, func() bool { return len(here) == 1 })
	onLoop(r2, func() bool {
		r2.h.folderGone = root
		core{r2.h}.ProjectSession("/src/empty", always, func() { t.Error("one whose folder is gone goes on") })
		return true
	})
	<-r2.s.Quit()
	if err := r2.h.relaunched(); !errors.As(err, &in) || in != (RelaunchIn{Session: FreshSession, Folder: "/src/empty"}) || ReadNext(in.Next()) != in {
		t.Errorf("it starts again as %+v", in)
	}
	r2.h.work.leave()
}

// TestAWindowComesBackToItsTerminal: the terminal panel was open on a shell of the session's, and the next
// window opens it again, with the shell in it and the keyboard left to the page; nothing is said of a shell
// that waits. Closed, it stays closed and the shell is told of. The name is the one the session has, also when
// the window had the session before it had a daemon to ask.
func TestAWindowComesBackToItsTerminal(t *testing.T) {
	useLineShell(t)
	db, err := openDaemonStoreAt(t, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	d := startDaemonWith(t, "", map[string][]string{}, daemonOpts{prefs: map[string]string{prefMenuHide: "false"}, modules: []module.Module{worksession.New(db, func(string) bool { return false })}})
	p := (&projectRecord{root: t.TempDir(), chosen: map[string]string{}}).of(t)
	p.Sessions = true
	dir, err := os.MkdirTemp("", "ws") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(sessionhost.Folder(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	over := make(chan struct{})
	start := func(_ context.Context, id string) error {
		ln, err := ipc.Listen(ipc.AddrIn(sessionhost.Folder(dir), id+".sock"), nil)
		if err != nil {
			return err
		}
		s := client.NewSession(d.sock, nil).As(p.Name + "-session")
		h := sessionhost.New(sessionhost.Options{Session: id, Product: p.Name, Daemon: s, NoCrew: true})
		go func() { defer close(over); defer s.Close(); _ = h.Serve(ln) }()
		return nil
	}
	fresh := true
	window := func() *running {
		work := &workSession{id: "mine", fresh: fresh, stateDir: dir, product: p.Name, start: start}
		fresh = false
		r := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{work: work, sessionDir: dir, seams: seamsFor(t)}, p))
		onLoop(r, func() bool { r.h.layoutEvery = 20 * time.Millisecond; return true })
		r.waitWithin(t, "attached and laid out", daemonWait, func() bool {
			return onLoop(r, func() bool { w, _ := r.h.work.now(); return w != nil && r.h.layoutKnown })
		})
		return r
	}
	kept := func(r *running, what string, ok func(store.WorkSession) bool) {
		t.Helper()
		r.waitWithin(t, what, daemonWait, func() bool { w, _, _ := db.WorkSession(context.Background(), "mine"); return ok(w) })
	}
	leave := func(r *running) { onLoop(r, func() bool { r.h.work.leave(); return true }) }
	shells := func(r *running) int { return onLoop(r, r.h.terminals.sessionShells) }

	r := window()
	onLoop(r, func() bool { r.h.terminals.toggleTerminal(); return true })
	r.waitWithin(t, "the shell in the session", daemonWait, func() bool { // the tab is there while it starts, slowly on Windows
		return shells(r) == 1 && onLoop(r, func() bool { return len(r.h.terminals.starting) == 0 })
	})
	kept(r, "the panel kept", func(w store.WorkSession) bool { return strings.Contains(w.Layout, `"terminal":true`) })
	if err := db.RenameWorkSession(context.Background(), "mine", "the greeter"); err != nil {
		t.Fatal(err)
	}
	leave(r)

	r = window()
	r.waitWithin(t, "the panel open, its shell in it", daemonWait, func() bool { return r.termShown() && shells(r) == 1 })
	if r.focused("terminalView") {
		t.Error("the terminal has the keyboard, which nobody gave it")
	}
	if onLoop(r, func() bool { return r.h.panelCovered("terminal") }) {
		t.Error("the page lies over the terminal")
	}
	if r.noticed("A terminal runs on in this session") {
		t.Error("the shell that is shown is told of")
	}
	r.waitWithin(t, "its name", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.sessionName == "the greeter" }) })
	onLoop(r, func() bool {
		r.h.sessionName = "guessed before there was a daemon"
		r.h.connected = false
		r.h.start()
		return true
	})
	r.waitWithin(t, "its name, once there is a daemon", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.sessionName == "the greeter" }) })
	onLoop(r, func() bool { r.h.terminals.toggleTerminal(); return true }) // covered or not, until it is closed
	if r.termShown() {
		onLoop(r, func() bool { r.h.terminals.toggleTerminal(); return true })
	}
	kept(r, "the panel closed", func(w store.WorkSession) bool { return !strings.Contains(w.Layout, "terminal") })
	leave(r)

	r = window()
	r.waitWithin(t, "the shell told of", daemonWait, func() bool { return r.noticed("A terminal runs on in this session") })
	if r.termShown() {
		t.Error("the panel is open, and was closed")
	}
	leave(r)

	// what has the keyboard as the panel comes keeps it: what is typed there is not for a shell
	type place struct {
		what string
		take func(h *Host)
		has  func(h *Host) bool
		late func(h *Host) // in the turn in which the panel comes: toTree
	}
	page := func(h *Host) bool { return h.within("editor") }
	tree := func(h *Host) bool { return h.within("explorerTree") }
	toTree := func(h *Host) { h.showPanel("explorer"); h.focusWindow("explorer") }
	for _, c := range []place{
		{"the page", (*Host).focusEditor, page, nil},
		{"the tree", toTree, tree, nil},
		{"the tree, not laid out yet", (*Host).focusEditor, page, toTree},
		{"a dialog", func(h *Host) { h.sessionList.open() }, func(h *Host) bool { return slices.IndexFunc(h.shownWindows(), h.hasKeyboard) < 0 }, nil},
		{"the page alone", func(h *Host) { h.toggleMenuBar(); h.focusEditor() }, func(h *Host) bool { return page(h) && h.prefs.menuHidden }, nil},
	} {
		r = window()
		r.waitWithin(t, "the shell waiting", daemonWait, func() bool {
			return onLoop(r, func() bool { _, n := r.h.work.waitingShells(); return n == 1 })
		})
		has := func() bool { return onLoop(r, func() bool { return c.has(r.h) }) }
		onLoop(r, func() bool { c.take(r.h); return true })
		r.waitWithin(t, "the keyboard in "+c.what, daemonWait, has)
		onLoop(r, func() bool {
			if c.late != nil {
				c.late(r.h)
				c.has = tree
			}
			r.h.showTerminals()
			return true
		})
		r.waitWithin(t, "the panel, its shell in it", daemonWait, func() bool {
			return r.termShown() && shells(r) == 1 && onLoop(r, func() bool { return len(r.h.terminals.starting) == 0 })
		})
		time.Sleep(50 * time.Millisecond) // for a panel or a tab that takes it once it is laid out
		if !has() {
			t.Errorf("%s had the keyboard, and hasn't after the terminal came", c.what)
		}
		if onLoop(r, func() bool { return r.h.panelCovered("terminal") }) {
			t.Errorf("%s had the keyboard, and its window lies over the terminal", c.what)
		}
		onLoop(r, func() bool { r.h.closeDrawer("terminal"); return true })
		time.Sleep(100 * time.Millisecond) // a few of layoutEvery
		kept(r, "the panel closed again", func(w store.WorkSession) bool { return !strings.Contains(w.Layout, "terminal") })
		leave(r)
	}
	_ = sessionhost.End(context.Background(), dir, "mine")
	select {
	case <-over:
	case <-time.After(10 * time.Second):
		t.Error("the session's process did not end")
	}
}
