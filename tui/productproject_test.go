package tui

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/autodoc/tui/todos"
)

// ANOTHER PROGRAM'S PROJECT AND ITS KB. The program is the stand-in (product_test.go), with a record
// of its own that the cells move: which folder is its project, and which KB was chosen for it.

// projectRecord is the stand-in's record: a project folder, and the KB chosen for each.
type projectRecord struct {
	mu      sync.Mutex
	root    string
	chosen  map[string]string // by project folder
	told    []string          // KBChosen's and KBRenamed's calls, in order
	refuses error             // what either answers
}

func (p *projectRecord) of(t *testing.T) *Product {
	t.Helper()
	out := standInProduct(t)
	out.Project = func() string { p.mu.Lock(); defer p.mu.Unlock(); return p.root }
	out.KB = func() string { p.mu.Lock(); defer p.mu.Unlock(); return p.chosen[p.root] }
	out.KBChosen = func(name string) error {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.told = append(p.told, "chosen "+name)
		if p.refuses == nil {
			p.chosen[p.root] = name
		}
		return p.refuses
	}
	out.KBRenamed = func(from, to string) error {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.told = append(p.told, "renamed "+from+" "+to)
		if p.refuses == nil && p.chosen[p.root] == from {
			p.chosen[p.root] = to
		}
		return p.refuses
	}
	return out
}

func (p *projectRecord) calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.told)
}

func (p *projectRecord) set(change func()) { p.mu.Lock(); defer p.mu.Unlock(); change() }

// twoKBs are the notes of a daemon with two KBs, the same relative path in both.
func twoKBs() map[string][]string {
	return map[string][]string{"ka": {"same.md", "of ka\n"}, "kb": {"same.md", "of kb\n", "only.md", "only kb\n"}}
}

func runProject(t *testing.T, d *daemon, p *Product) *running {
	t.Helper()
	r := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{}, p))
	r.waitWithin(t, "a KB entered", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.entered && len(r.h.files.Paths) > 0 }) })
	return r
}

// said is how many notifications kept hold text.
func (r *running) said(text string) int {
	return onLoop(r, func() int {
		n := 0
		for _, x := range r.h.noticeLog.Items {
			if strings.Contains(x.Text, text) {
				n++
			}
		}
		return n
	})
}

func (r *running) kbInUse() string { return onLoop(r, func() string { return r.h.ws }) }

// TestTheKBAWindowStartsOn: the project's own choice is entered with no word; with none, the KB used
// last, else the first ready one, and that is said once, by name, with the record left as it was. A
// reconnect says nothing again.
func TestTheKBAWindowStartsOn(t *testing.T) {
	d := startDaemon(t, twoKBs())
	for _, c := range []struct {
		name, chosen, last, enters string
		says                       string // "" is nothing said
	}{
		{"its own choice", "kb", "ka", "kb", ""},
		{"none chosen, one used last", "", "kb", "kb", "the KB in use is kb: none is chosen"},
		{"none chosen, none used", "", "", "ka", "the KB in use is ka: none is chosen"},
		{"a choice that is gone", "gone", "", "ka", "the KB in use is ka: gone, chosen for this project, is not ready"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rec := &projectRecord{root: t.TempDir(), chosen: map[string]string{}}
			if c.chosen != "" {
				rec.chosen[rec.root] = c.chosen
			}
			p := rec.of(t)
			if c.last != "" {
				if err := os.WriteFile(lastWorkspace(p.StateDir), []byte(c.last+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			r := runProject(t, d, p)
			if got := r.kbInUse(); got != c.enters {
				t.Fatalf("started on %q, want %q", got, c.enters)
			}
			onLoop(r, func() bool { r.h.start(); return true })
			r.waitWithin(t, "the connection again, and its workspaces", daemonWait, func() bool {
				return onLoop(r, func() bool { return r.h.connected && r.h.entered && r.h.wsListing == 0 })
			})
			if c.says != "" && r.said(c.says) != 1 || c.says == "" && r.said("the KB in use is") != 0 {
				t.Errorf("said %d times %q, and %d times that a KB is in use", r.said(c.says), c.says, r.said("the KB in use is"))
			}
			if got := rec.calls(); len(got) != 0 {
				t.Errorf("the record was told %q with nothing picked", got)
			}
		})
	}
}

// TestPickingAKBIsTheProjectsChoice: the picker's row is entered at once and the program told; the
// row already in use is told too, with no second enter; an answer the record could not keep is said,
// and the switch stands.
func TestPickingAKBIsTheProjectsChoice(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, twoKBs())
	rec := &projectRecord{root: t.TempDir(), chosen: map[string]string{}}
	r := runProject(t, d, rec.of(t))
	pick := func(name string) uint64 {
		return onLoop(r, func() uint64 {
			i := slices.IndexFunc(r.h.workspaces.All(), func(w wsInfo) bool { return w.name == name })
			before := r.h.epoch
			r.h.useWorkspace(i)
			return uint64(r.h.epoch - before)
		})
	}
	if n := pick("ka"); n != 0 { // the fallback it started on
		t.Errorf("picking the KB in use entered it %d times", n)
	}
	rec.set(func() { rec.refuses = errors.New("the disk is full") })
	if n := pick("kb"); n != 1 || r.kbInUse() != "kb" {
		t.Errorf("entered %d times, on %q", n, r.kbInUse())
	}
	r.waitKept(t, "the disk is full")
	rec.set(func() { rec.refuses = nil })
	pick("kb")
	if got, want := rec.calls(), []string{"chosen ka", "chosen kb", "chosen kb"}; !slices.Equal(got, want) {
		t.Errorf("the program was told %q, want %q", got, want)
	}
}

// TestAProjectMoves: the program shows another folder, with no restart. A relative open, the next
// terminal and the status line follow; what was asked for the project before is stale, and stays so
// after a move back; the workspace's own work is not. The new project's KB is entered, or, not
// ready, the one in use stays and that is said.
func TestAProjectMoves(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, twoKBs())
	a, b := t.TempDir(), t.TempDir()
	rec := &projectRecord{root: a, chosen: map[string]string{a: "ka", b: "kb"}}
	r := runProject(t, d, rec.of(t))
	var use error
	move := func(to string) {
		onLoop(r, func() bool {
			rec.set(func() { rec.root = to })
			core{r.h}.ProjectMoved()
			if kb := r.h.product.KB(); kb != "" {
				use = core{r.h}.UseWorkspace(kb)
			}
			return true
		})
	}
	tickets := onLoop(r, func() [2]feature.Ticket {
		return [2]feature.Ticket{core{r.h}.Ticket(nil, feature.TicketProject), core{r.h}.Ticket(nil, feature.TicketSession)}
	})
	move(b)
	if use != nil || r.kbInUse() != "kb" {
		t.Errorf("moved to b: %v, on the KB %q", use, r.kbInUse())
	}
	at := onLoop(r, func() [3]string {
		p, err := r.h.resolveOpenPath("x/y.go")
		if err != nil {
			p = err.Error()
		}
		return [3]string{p, r.h.terminals.folder(), r.h.whereNow()}
	})
	if want := [3]string{filepath.Join(b, "x", "y.go"), b, filepath.Base(b) + " · kb"}; at != want {
		t.Errorf("a relative open, a terminal and the status line are at %q, want %q", at, want)
	}
	move(a)
	if onLoop(r, func() bool { return tickets[0].Current() || !tickets[1].Current() }) {
		t.Error("work asked for the first project counts after a move back, or the connection's does not")
	}
	rec.set(func() { rec.chosen[b] = "gone" })
	move(b)
	if !errors.Is(use, errWorkspaceNotReady) || r.kbInUse() != "ka" {
		t.Errorf("a KB that is not ready: %v, on %q", use, r.kbInUse())
	}
	r.waitKept(t, "the KB in use is ka: gone, chosen for this project, is not ready")
	if got := rec.calls(); len(got) != 0 {
		t.Errorf("a move told the record %q", got)
	}
}

// TestAMoveLeavesTheConnectionsWords: the project moves while the window is connected, and while it is
// not. The status line names the new project, and the state it was in; and the file shown, in no
// workspace, has its badge there once it is outside the project, and has none in it.
func TestAMoveLeavesTheConnectionsWords(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, twoKBs())
	a, b := t.TempDir(), t.TempDir()
	abs := filepath.Join(a, "main.go")
	if err := os.WriteFile(abs, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := &projectRecord{root: a, chosen: map[string]string{a: "ka", b: "ka"}}
	r := runProject(t, d, rec.of(t))
	onLoop(r, func() bool { r.h.openAbsolute(abs); return true })
	r.waitWithin(t, abs, daemonWait, func() bool { return onLoop(r, func() bool { return r.h.file.open && r.h.file.path == abs }) })
	source := func(name string) string {
		return onLoop(r, func() string { v, _ := r.h.p.Tree().Source(name); return v.Raw })
	}
	for _, state := range []string{"", "connecting", "disconnected", "older backend"} {
		for _, to := range []string{b, a} {
			onLoop(r, func() bool {
				r.h.showWhere(state)
				rec.set(func() { rec.root = to })
				core{r.h}.ProjectMoved()
				return true
			})
			want := filepath.Base(to) + " · ka"
			if state != "" {
				want += " [" + state + "]"
			}
			if got := onLoop(r, func() string { return r.h.where }); got != want {
				t.Errorf("moved while %q: the line says %q, want %q", state, got, want)
			}
			if badge := strings.Contains(source("App.statusCenter"), "no workspace"); badge != (to == b) {
				t.Errorf("moved while %q: the file's badge is %v, in its own project %v", state, badge, to == a)
			}
		}
	}
}

// TestAProjectsOwnFileNeedsNoWorkspace: a file under the project that no workspace holds opens with
// no badge, toast or question, and is named by its path in the project; one elsewhere has them, as in AutoDoc's window.
func TestAProjectsOwnFileNeedsNoWorkspace(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, twoKBs())
	root, away := t.TempDir(), t.TempDir()
	for _, dir := range []string{root, away} {
		dir = filepath.Join(dir, "sub")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rec := &projectRecord{root: root, chosen: map[string]string{root: "ka"}}
	r := runProject(t, d, rec.of(t))
	for _, c := range []struct {
		dir string
		own bool
	}{{root, true}, {away, false}} {
		abs := filepath.Join(c.dir, "sub", "main.go")
		onLoop(r, func() bool { r.h.openAbsolute(abs); return true })
		r.waitWithin(t, abs, daemonWait, func() bool { return onLoop(r, func() bool { return r.h.file.open && r.h.file.path == abs }) })
		title := onLoop(r, func() string { return r.h.fileTitle(*r.h.file) })
		badge := strings.Contains(title, "no workspace")
		if toast := r.said("is in no workspace") > 0; badge == c.own || toast == c.own {
			t.Errorf("%s: a badge %v, a toast %v; the project's own file has neither, another both", abs, badge, toast)
		}
		want := abs // the project's own file by its path there
		if c.own {
			want = filepath.Join("sub", "main.go")
		}
		if !strings.HasPrefix(title, want) {
			t.Errorf("%s is titled %q, want %q", abs, title, want)
		}
		r.waitStatus(t, "opened "+want)
	}
}

// TestOpeningAFileIsNoChoiceOfKB: a file of the other KB opens, and saves, in its own workspace, and
// the KB in use stays: with one relative path in both, each is its own.
func TestOpeningAFileIsNoChoiceOfKB(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, twoKBs())
	rec := &projectRecord{root: t.TempDir(), chosen: map[string]string{}}
	rec.chosen[rec.root] = "ka"
	r := runProject(t, d, rec.of(t))
	for ws, text := range map[string]string{"kb": "of kb\n", "ka": "of ka\n"} {
		onLoop(r, func() bool { core{r.h}.OpenRef(ws, "same.md"); return true })
		r.waitWithin(t, ws+"'s file", daemonWait, func() bool {
			return onLoop(r, func() bool { return r.h.file.open && r.h.file.ws == ws && r.h.core.Value() == text })
		})
		if got := r.kbInUse(); got != "ka" {
			t.Fatalf("opening %s's file changed the KB to %q", ws, got)
		}
	}
	onLoop(r, func() bool { core{r.h}.OpenRef("kb", "same.md"); return true })
	r.waitWithin(t, "kb's file again", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.file.ws == "kb" }) })
	onLoop(r, func() bool { r.h.core.SetValue("changed\n"); r.h.save(); return true })
	r.waitWithin(t, "the save", daemonWait, func() bool { return d.read(t, "kb", "same.md") == "changed\n" })
	if got := d.read(t, "ka", "same.md"); got != "of ka\n" {
		t.Errorf("ka's file of the same path is %q", got)
	}
}

// TestTheTasksPanelIsTheKBs: in the window itself, the tasks panel, open, shows the store of the KB in
// use, and the next one's when another KB is picked, though the first is still listed.
func TestTheTasksPanelIsTheKBs(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, twoKBs())
	rec := &projectRecord{root: t.TempDir(), chosen: map[string]string{}}
	rec.chosen[rec.root] = "ka"
	r := runProject(t, d, rec.of(t))
	tasks := onLoop(r, func() *todos.Todos {
		for _, f := range r.h.reg.Features {
			if x, ok := f.(*todos.Todos); ok {
				return x
			}
		}
		return nil
	})
	r.command(t, "todos")
	shows := func(kb string) {
		t.Helper()
		r.waitWithin(t, kb+"'s store", daemonWait, func() bool {
			return onLoop(r, func() bool { s := tasks.Snapshot(); return s.HasStore && s.Store == kb })
		})
	}
	shows("ka")
	onLoop(r, func() bool {
		r.h.useWorkspace(slices.IndexFunc(r.h.workspaces.All(), func(w wsInfo) bool { return w.name == "kb" }))
		return true
	})
	shows("kb")
}

// TestAKBThatGoes: the window moved from project a, on ka, to b, on kb, and kb is served no more. ka,
// the only one left, is entered and said, since it is not b's choice, though it was a's. With none
// left no KB is in use: the status line names the project still, and an open file of the project's is
// checked against the disk as the window connects again.
func TestAKBThatGoes(t *testing.T) {
	t.Parallel()
	var gone sync.Map
	d := startDaemonWith(t, "", twoKBs(), daemonOpts{gone: func(name string) bool { _, ok := gone.Load(name); return ok }})
	a, b := t.TempDir(), t.TempDir()
	rec := &projectRecord{root: a, chosen: map[string]string{a: "ka", b: "kb"}}
	r := runProject(t, d, rec.of(t))
	onLoop(r, func() bool {
		rec.set(func() { rec.root = b })
		core{r.h}.ProjectMoved()
		return core{r.h}.UseWorkspace("kb") == nil
	})
	goes := func(name string) {
		gone.Store(name, true)
		onLoop(r, func() bool { r.h.loadWorkspaces(); return true })
	}
	goes("kb")
	r.waitKept(t, "the KB in use is ka: kb, chosen for this project, is not ready")
	if got := r.kbInUse(); got != "ka" {
		t.Errorf("the KB in use is %q", got)
	}
	abs := filepath.Join(b, "main.go")
	if err := os.WriteFile(abs, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	onLoop(r, func() bool { r.h.openAbsolute(abs); return true })
	r.waitWithin(t, "the project's file", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.file.open && r.h.file.path == abs }) })
	goes("ka")
	r.waitWithin(t, "no KB in use", daemonWait, func() bool { return r.kbInUse() == "" })
	if got, want := onLoop(r, r.h.whereNow), filepath.Base(b)+" · no KB"; got != want {
		t.Errorf("the status line says %q, want %q", got, want)
	}
	// a change the window's own watch is not told of: it asks only as it connects
	onLoop(r, func() bool { r.h.unwatchFile(r.h.active); return true })
	if err := os.WriteFile(abs, []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	onLoop(r, func() bool { r.h.start(); return true })
	r.waitWithin(t, "the file read again", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.core.Value() == "two\n" }) })
}

// TestARenamedKBStaysTheProjects: the KB in use is renamed in this window, then by another client,
// the daemon serving it under the new name each time. It stays in use, through the listings that
// follow, and the program is told each time, once.
func TestARenamedKBStaysTheProjects(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n"), "kb": fileDir(t, "b.md", "b\n")})
	rec := &projectRecord{root: t.TempDir(), chosen: map[string]string{}}
	rec.chosen[rec.root] = "ka"
	p := rec.of(t)
	r := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{}, p))
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 })
	})
	other := NewSession(d.sock, nil)
	if err := other.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	rename := func(from, to string, tell func()) {
		t.Helper()
		onLoop(r, func() bool { // on the loop, so no listing of this window's falls between the two
			if _, err := other.Call(context.Background(), "workspace.rename", from, to); err != nil {
				t.Error(err)
			}
			tell()
			r.h.loadWorkspaces()
			return true
		})
		r.waitWithin(t, "the listing after it", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.wsListing == 0 }) })
		if got := r.kbInUse(); got != to {
			t.Errorf("%s renamed %s, the KB in use is %q", from, to, got)
		}
	}
	rename("ka", "ka2", func() { r.h.saved(r.h.wsHeld("ka"), map[string]any{"name": "ka2"}) })
	rename("ka2", "ka3", func() {
		r.h.applyEvents([]peerEvent{{seq: 1, kind: "workspace.renamed", workspace: "ka2", client: "another", detail: "ka3"}})
	})
	if got, want := rec.calls(), []string{"renamed ka ka2", "renamed ka2 ka3"}; !slices.Equal(got, want) {
		t.Errorf("the program was told %q, want %q", got, want)
	}
	if r.said("the KB in use is") != 0 {
		t.Error("a renamed KB is said to be another than the project's")
	}
}

// TestANewFileIsTheProjects: in another program's project a file is named in the project's folder, and is
// called what was typed, whichever KB stands beside it. A path that leaves the folder is refused, and a whole
// path goes anywhere.
func TestANewFileIsTheProjects(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	rec := &projectRecord{root: root, chosen: map[string]string{root: "kb"}}
	d := startDaemonWith(t, "", map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{})
	p := rec.of(t)
	r := runProject(t, d, p)
	for name, at := range map[string]string{"hello.go": filepath.Join(root, "hello.go"), "sub/Makefile": filepath.Join(root, "sub", "Makefile"), filepath.Join(elsewhere, "x.txt"): filepath.Join(elsewhere, "x.txt")} {
		onLoop(r, func() bool {
			r.h.activate(r.h.newBuffer())
			r.h.editor.SetValue("of " + filepath.Base(at))
			r.h.nameDraft(nil)
			r.h.createFile(name)
			return true
		})
		r.waitWithin(t, name, daemonWait, func() bool { b, err := os.ReadFile(at); return err == nil && string(b) == "of "+filepath.Base(at) })
		r.waitWithin(t, name+" open as it is called", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.file.open && r.h.file.path == at }) })
	}
	onLoop(r, func() bool {
		r.h.activate(r.h.newBuffer())
		r.h.nameDraft(nil)
		r.h.createFile("../out.go")
		return true
	})
	if said := r.source("App.fileNameError"); !strings.Contains(said, "not in the project's folder") {
		t.Errorf("a path that leaves the project: %q", said)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "out.go")); err == nil {
		t.Error("it was written outside the project")
	}
}

// TestAnotherProgramsTextsNameItself: in every language AutoDoc's name is the program's, but in the texts that
// mean AutoDoc whoever shows them.
func TestAnotherProgramsTextsNameItself(t *testing.T) {
	files, err := fs.Glob(qmlFiles, "i18n/*.xml")
	if err != nil || len(files) != 6 {
		t.Fatalf("the catalogs: %q, %v", files, err)
	}
	for _, name := range files {
		own, _ := fs.ReadFile(qmlFiles, name)
		b, err := fs.ReadFile(productFiles{FS: qmlFiles, title: "Stand-in"}, name)
		if err != nil {
			t.Fatal(err)
		}
		was, is := catalogMessage.FindAllSubmatch(own, -1), catalogMessage.FindAllSubmatch(b, -1)
		if len(was) != len(is) {
			t.Fatalf("%s: %d messages, and %d", name, len(was), len(is))
		}
		named := 0
		for i, m := range is {
			id, about := string(m[1]), false
			for _, p := range aboutAutodoc {
				about = about || strings.HasPrefix(id, p)
			}
			switch {
			case id != string(was[i][1]), about && !bytes.Equal(m[0], was[i][0]):
				t.Errorf("%s: %s has changed", name, id)
			case !about && bytes.Contains(m[0], []byte("AutoDoc")):
				t.Errorf("%s: %s names AutoDoc:\n%s", name, id, m[0])
			case bytes.Contains(m[0], []byte("Stand-in")):
				named++
			}
		}
		if named < 20 {
			t.Errorf("%s: the program is named %d times", name, named)
		}
	}
	got := inItsName([]byte(`<message id="x"><translation>AutoDoc이 AutoDoc의 창을 AutoDoc을</translation></message>`), "AutoCode")
	if want := "AutoCode이(가) AutoCode의 창을 AutoCode을(를)"; !strings.Contains(string(got), want) {
		t.Errorf("%s, want %s in it", got, want)
	}
}

// TestAProjectsFirstKB: with no KB a new file of the project's is made with no word of a workspace,
// and no list is asked for again and again. The first KB there is, made here or by another program,
// is entered and said once, since nobody chose it for the project; and once more after a move to
// another project that has chosen none.
func TestAProjectsFirstKB(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{})
	a, b := t.TempDir(), t.TempDir()
	rec := &projectRecord{root: a, chosen: map[string]string{}}
	p := rec.of(t)
	r := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{}, p))
	r.waitWithin(t, "no KB in use", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.noWorkspace && r.h.wsListing == 0 }) })

	onLoop(r, func() bool { r.h.nameDraft(nil); r.h.createFile("main.go"); return true })
	r.waitWithin(t, "the project's file", daemonWait, func() bool {
		return onLoop(r, func() bool {
			return r.h.file.open && r.h.file.path == filepath.Join(a, "main.go") && r.h.wsListing == 0
		})
	})
	if n := r.said("no such workspace"); n != 0 || onLoop(r, func() bool { return r.h.listRetry != 0 }) {
		t.Errorf("with no KB it was said %d times that there is none, or its files are asked for again", n)
	}

	other := NewSession(d.sock, nil)
	if err := other.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Call(context.Background(), "workspace.add", "first", fileDir(t, "a.md", "a\n")); err != nil {
		t.Fatal(err)
	}
	r.waitKept(t, "the KB in use is first: none is chosen")
	onLoop(r, func() bool { rec.set(func() { rec.root = b }); core{r.h}.ProjectMoved(); return true })
	r.waitWithin(t, "said for the other project", daemonWait, func() bool { return r.said("the KB in use is first: none is chosen") == 2 })
}
