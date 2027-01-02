package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/index"
	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/workspace"
)

// varsstart_test.go: a document's $NAME refs resolve with its workspace's variables from the first
// pass after a start (docs/decisions/todos.md#resolving-refs-in-every-document). The registry
// these cells hand the workspaces answers as the todo system does: a workspace's variables are
// keyed by its root, which it knows only while the workspace is served (TodoRoots).

// servedVars is a todo registry whose variables are those of the workspaces m serves now, opened:
// KB_ROOT their root, and $HOME for a path in none. effective, when set, is its Effective.
func servedVars(m *Workspaces, effective func(ctx context.Context, root string) (map[string]string, error)) TodoStores {
	return func(context.Context) (TodoRegistry, error) {
		r := TodoRegistry{Vars: map[string]map[string]string{"": {"HOME": "/h"}}, Effective: effective}
		for _, w := range m.List() {
			if w.Err() == nil {
				r.Vars[w.Root()] = map[string]string{"HOME": "/h", "KB_ROOT": w.Root()}
			}
		}
		return r, nil
	}
}

// kbRootFiles are a note with a $KB_ROOT relation and a $KB_ROOT Markdown link, both to a document
// that exists.
var kbRootFiles = map[string]string{
	"adrs/a.md":  "# A\n",
	"notes/n.md": "---\nrelated: [$KB_ROOT/adrs/a.md]\n---\nSee [the ADR]($KB_ROOT/adrs/a.md).\n",
}

// noteLinks are notes/n.md's links in workspace name: each one's raw text and whether it resolved.
func noteLinks(t *testing.T, m *Workspaces, name string) []index.Link {
	t.Helper()
	w, ok := m.Get(name)
	if !ok || w.Index() == nil {
		t.Fatalf("%s is not served", name)
	}
	ls, err := w.Index().Store().Links(context.Background(), "notes/n.md", nil)
	if err != nil {
		t.Fatal(err)
	}
	return ls
}

// allResolved reports whether the note's two links both reach adrs/a.md.
func allResolved(ls []index.Link) bool {
	if len(ls) != 2 {
		return false
	}
	for _, l := range ls {
		if !l.Resolved || l.Path != "adrs/a.md" {
			return false
		}
	}
	return true
}

// generationOf is the generation the index holds for path in workspace name.
func generationOf(t *testing.T, m *Workspaces, name, path string) int64 {
	t.Helper()
	w, _ := m.Get(name)
	page, err := w.Index().Store().Documents(context.Background(), index.DocumentsOpts{Paths: []string{path}})
	if err != nil || len(page.Docs) != 1 {
		t.Fatalf("%s in the index: %v, %v", path, page.Docs, err)
	}
	return page.Docs[0].Generation
}

// restarted is a second Workspaces over db, as the next daemon's: the registry set, then OpenAll,
// nothing else.
func restarted(t *testing.T, db *store.Store, effective func(context.Context, string) (map[string]string, error)) *Workspaces {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	m := New(ctx, db, Options{Poll: 20 * time.Millisecond, BatchDelay: 5 * time.Millisecond})
	t.Cleanup(func() {
		m.StopAll()
		cancel()
	})
	m.SetTodoStores(servedVars(m, effective))
	if err := m.OpenAll(); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestAStartReadsTheRegistryBeforeTheFirstPass: with a workspace stored before the start, the
// registry is read once the workspace is served and before its indexer runs, so when OpenAll
// returns the workspace's documents already resolve with KB_ROOT, and the first pass resolves the
// note's $KB_ROOT relation and Markdown link. Nothing else happens: no Add, no variable set, no
// file changed. A second start indexes nothing again.
func TestAStartReadsTheRegistryBeforeTheFirstPass(t *testing.T) {
	first, db := open(t)
	root := realTemp(t)
	writeAll(t, root, kbRootFiles)
	if _, err := db.AddWorkspace(context.Background(), "kb", root, nil, nil); err != nil {
		t.Fatal(err)
	}
	first.SetTodoStores(servedVars(first, nil))
	if err := first.OpenAll(); err != nil {
		t.Fatal(err)
	}
	if _, vars := first.storeAt(filepath.Join(root, "notes", "n.md")); vars.Get("KB_ROOT") != root {
		t.Fatalf("as OpenAll returns: KB_ROOT %q, want %q (the registry was read before the workspace was served)", vars.Get("KB_ROOT"), root)
	}
	indexed(t, first, "kb", 2)
	if ls := noteLinks(t, first, "kb"); !allResolved(ls) {
		t.Fatalf("after the first pass: %+v, want both links resolved to adrs/a.md", ls)
	}
	gen := generationOf(t, first, "kb", "notes/n.md")
	first.StopAll()

	next := restarted(t, db, nil)
	if _, vars := next.storeAt(filepath.Join(root, "notes", "n.md")); vars.Get("KB_ROOT") != root {
		t.Fatalf("at the second start: KB_ROOT %q, want %q", vars.Get("KB_ROOT"), root)
	}
	indexed(t, next, "kb", 2)
	if ls := noteLinks(t, next, "kb"); !allResolved(ls) {
		t.Errorf("after the second start: %+v, want both links resolved", ls)
	}
	if got := generationOf(t, next, "kb", "notes/n.md"); got != gen {
		t.Errorf("the second start indexed the note again (generation %d, was %d): its variables read differently", got, gen)
	}
}

// TestNoDocumentIsIndexedBeforeTheStartsRegistryRead: the workspaces' indexers are held while the
// registry is read at a start, so the first pass never runs with the variables read before it.
// The read here waits up to 2 s for the note to show up in the index: an indexer that was not
// held indexes it in that time, with KB_ROOT unset; a held one cannot, and the read gives up.
func TestNoDocumentIsIndexedBeforeTheStartsRegistryRead(t *testing.T) {
	m, db := open(t)
	root := realTemp(t)
	writeAll(t, root, kbRootFiles)
	if _, err := db.AddWorkspace(context.Background(), "kb", root, nil, nil); err != nil {
		t.Fatal(err)
	}
	vars := servedVars(m, nil)
	var waited atomic.Bool
	var early atomic.Pointer[[]index.Link] // the note's links, read during the start's read
	m.SetTodoStores(func(ctx context.Context) (TodoRegistry, error) {
		if w, ok := m.Get("kb"); ok && w.Err() == nil && w.Index() != nil && waited.CompareAndSwap(false, true) {
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				if ls, err := w.Index().Store().Links(ctx, "notes/n.md", nil); err == nil && len(ls) > 0 {
					early.Store(&ls)
					break
				}
			}
		}
		return vars(ctx)
	})
	if err := m.OpenAll(); err != nil {
		t.Fatal(err)
	}
	if !waited.Load() {
		t.Fatal("the registry was not read with kb served: this cell would show nothing")
	}
	if ls := early.Load(); ls != nil {
		t.Fatalf("the note was indexed before the start's registry read, with %+v: its indexer was not held", *ls)
	}
	indexed(t, m, "kb", 2)
	if ls := noteLinks(t, m, "kb"); !allResolved(ls) {
		t.Errorf("after the first pass: %+v, want both links resolved", ls)
	}
}

// TestAWorkspaceAddedLateResolvesItsVariables: a workspace added to a running daemon is known to
// the registry before its first pass, with nothing else read or changed.
func TestAWorkspaceAddedLateResolvesItsVariables(t *testing.T) {
	m, _ := open(t)
	m.SetTodoStores(servedVars(m, nil))
	if err := m.OpenAll(); err != nil {
		t.Fatal(err)
	}
	root := realTemp(t)
	writeAll(t, root, kbRootFiles)
	if _, err := m.Add(context.Background(), workspace.Spec{Name: "kb", Root: root}); err != nil {
		t.Fatal(err)
	}
	if _, vars := m.storeAt(filepath.Join(root, "notes", "n.md")); vars.Get("KB_ROOT") != root {
		t.Fatalf("as Add returns: KB_ROOT %q, want %q", vars.Get("KB_ROOT"), root)
	}
	indexed(t, m, "kb", 2)
	if ls := noteLinks(t, m, "kb"); !allResolved(ls) {
		t.Errorf("after the first pass: %+v, want both links resolved", ls)
	}
}

// TestAWorkspaceThatCannotBeServedAgainLeavesTheRegistry: a workspace served, then restarted
// (its patterns set) where neither the new start nor the old one's restore opens, is no longer
// served: the registry is read again, and its root's variables are gone from what the index holds.
func TestAWorkspaceThatCannotBeServedAgainLeavesTheRegistry(t *testing.T) {
	m, _ := open(t)
	m.SetTodoStores(servedVars(m, nil))
	root := realTemp(t)
	writeAll(t, root, kbRootFiles)
	if _, err := m.Add(context.Background(), workspace.Spec{Name: "kb", Root: root}); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(root, "notes", "n.md")
	if _, vars := m.storeAt(note); vars.Get("KB_ROOT") != root {
		t.Fatalf("served: KB_ROOT %q, want %q", vars.Get("KB_ROOT"), root)
	}
	startFault = func(name string) error { return errors.New("the root went away") }
	t.Cleanup(func() { startFault = nil })
	if err := m.SetPatterns(context.Background(), "kb", workspace.DefaultInclude(), workspace.DefaultExclude()); err == nil {
		t.Fatal("the restart started: this cell would show nothing")
	}
	if w, _ := m.Get("kb"); w.Err() == nil {
		t.Fatal("kb is still served: this cell would show nothing")
	}
	if err := m.TodoStoresSettled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, vars := m.storeAt(note); vars.Get("KB_ROOT") != "" {
		t.Errorf("kb no longer served: KB_ROOT %q, want none (the registry was not read again)", vars.Get("KB_ROOT"))
	}
}

// TestAStartRepairsAnIndexAnOlderStartLeftWithoutItsVariables: an index written while the registry
// gave the workspace none of its variables (an older build's start: only those of a path in no
// workspace) is repaired by the next start alone. The indexer version the note was indexed under
// names KB_ROOT without a value; the first pass finds it outdated and resolves both links.
func TestAStartRepairsAnIndexAnOlderStartLeftWithoutItsVariables(t *testing.T) {
	old, db := open(t)
	root := realTemp(t)
	writeAll(t, root, kbRootFiles)
	// the older build's registry: read before any workspace was served, so no root in it
	old.SetTodoStores(func(context.Context) (TodoRegistry, error) {
		return TodoRegistry{Vars: map[string]map[string]string{"": {"HOME": "/h"}}}, nil
	})
	if _, err := old.Add(context.Background(), workspace.Spec{Name: "kb", Root: root}); err != nil {
		t.Fatal(err)
	}
	indexed(t, old, "kb", 2)
	for _, l := range noteLinks(t, old, "kb") {
		if l.Resolved {
			t.Fatalf("the older index resolved %q: this cell would show nothing", l.Raw)
		}
	}
	old.StopAll()

	next := restarted(t, db, nil)
	eventually(t, "the next start alone resolves both links", func() bool { return allResolved(noteLinks(t, next, "kb")) })
}

// TestAWorkspaceWhoseRootCameBackResolvesItsVariables: a workspace that could not be opened at the
// start has no root in the registry; served again once it opens (here, its patterns set), the
// registry is read before its first pass, as at a start.
func TestAWorkspaceWhoseRootCameBackResolvesItsVariables(t *testing.T) {
	m, db := open(t)
	root := realTemp(t)
	writeAll(t, root, kbRootFiles)
	if _, err := db.AddWorkspace(context.Background(), "kb", root, nil, nil); err != nil {
		t.Fatal(err)
	}
	startFault = func(name string) error { return errors.New("the root is not there yet") }
	t.Cleanup(func() { startFault = nil })
	m.SetTodoStores(servedVars(m, nil))
	if err := m.OpenAll(); err != nil {
		t.Fatal(err)
	}
	if w, _ := m.Get("kb"); w.Err() == nil {
		t.Fatal("kb was served: this cell would show nothing")
	}
	startFault = nil
	if err := m.SetPatterns(context.Background(), "kb", workspace.DefaultInclude(), workspace.DefaultExclude()); err != nil {
		t.Fatal(err)
	}
	if _, vars := m.storeAt(filepath.Join(root, "notes", "n.md")); vars.Get("KB_ROOT") != root {
		t.Fatalf("served again: KB_ROOT %q, want %q", vars.Get("KB_ROOT"), root)
	}
	indexed(t, m, "kb", 2)
	if ls := noteLinks(t, m, "kb"); !allResolved(ls) {
		t.Errorf("served again: %+v, want both links resolved", ls)
	}
}

// TestTheIndexsVariablesAreComparedWithTheWorkspaces: the variables the index holds for a served
// workspace are compared with the ones the todo system answers for it (Effective, workspace.vars'),
// after each read of the registry and at each poll. A registry that gives the workspace none of its
// own (the fault this guards against) is said once two comparisons saw it: index.status's
// vars_disagree names KB_ROOT, and an event is logged. Once a read agrees, it is no longer said.
func TestTheIndexsVariablesAreComparedWithTheWorkspaces(t *testing.T) {
	m, db := open(t)
	root := realTemp(t)
	writeAll(t, root, kbRootFiles)
	effective := func(_ context.Context, r string) (map[string]string, error) {
		return map[string]string{"HOME": "/h", "KB_ROOT": r}, nil
	}
	var right atomic.Bool // the registry gives the workspace its own variables
	m.SetTodoStores(func(ctx context.Context) (TodoRegistry, error) {
		r, _ := servedVars(m, effective)(ctx)
		if !right.Load() {
			delete(r.Vars, root) // the workspace's own variables missing, as before a fix
		}
		return r, nil
	})
	if _, err := m.Add(context.Background(), workspace.Spec{Name: "kb", Root: root}); err != nil {
		t.Fatal(err)
	}
	w, _ := m.Get("kb")
	said := func() string { return w.(*view).VarsDisagree() }
	eventually(t, "vars_disagree naming KB_ROOT", func() bool { return strings.Contains(said(), "KB_ROOT") })
	saidOnce(t, db, "kb")
	right.Store(true)
	m.TodoStoresChanged()
	if err := m.TodoStoresSettled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := said(); got != "" {
		t.Errorf("vars_disagree %q once the registry agrees: want none", got)
	}
}

// TestTwoSpellingsOfOnePathAgree: a root added as C:/kb is C:\kb where the disk says it, and a ref
// starts at the same folder by either, so no disagreement is said of it. Another folder, another
// case, and a value that is no path still differ.
func TestTwoSpellingsOfOnePathAgree(t *testing.T) {
	for _, c := range []struct {
		a, b            string
		windows, differ bool
	}{
		{`C:\Users\u\kb`, "C:/Users/u/kb", true, false},
		{`\\server\share\kb`, "//server/share/kb", true, false},
		{`C:\Users\u\kb`, "C:/Users/u/other", true, true},
		{`C:\Users\u\kb`, "c:/Users/u/kb", true, true},
		{`a\b`, "a/b", true, true},
		{"C:/kb", "", true, true},
		{"/srv/kb", "/srv/kb", false, false},
		{"/srv/kb", "/srv/other", false, true},
		{`/srv/a\b`, "/srv/a/b", false, true}, // a backslash is a name's own character on Unix
	} {
		got := varsDifferFor(map[string]string{"KB_ROOT": c.a}, map[string]string{"KB_ROOT": c.b}, c.windows)
		if (got != "") != c.differ {
			t.Errorf("%q and %q, Windows' rule %v: said %q, want a difference %v", c.a, c.b, c.windows, got, c.differ)
		}
	}
}

// disagreeEvents counts the workspace.vars_disagree events logged for workspace name naming KB_ROOT.
func disagreeEvents(t *testing.T, db *store.Store, name string) int {
	t.Helper()
	evs, _, _, err := db.Events(context.Background(), 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if e.Kind == "workspace.vars_disagree" && e.Workspace == name && strings.Contains(e.Detail, "KB_ROOT") {
			n++
		}
	}
	return n
}

// saidOnce fails t unless one workspace.vars_disagree event naming KB_ROOT is logged for workspace
// name. It waits for it: noteVars records the disagreement for index.status, then logs the event.
func saidOnce(t *testing.T, db *store.Store, name string) {
	t.Helper()
	eventually(t, "the workspace.vars_disagree event", func() bool { return disagreeEvents(t, db, name) > 0 })
	if n := disagreeEvents(t, db, name); n != 1 {
		t.Errorf("%d workspace.vars_disagree events naming KB_ROOT, want 1", n)
	}
}

// suspected is the disagreement seen once and not yet said for workspace name, "" for none.
func suspected(m *Workspaces, name string) string {
	w, ok := m.Get(name)
	if !ok {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.varsSuspect[w.(*view).s.id]
}

// effectiveOwn is a todo system's Effective that gives each root its own KB_ROOT.
func effectiveOwn(_ context.Context, r string) (map[string]string, error) {
	return map[string]string{"HOME": "/h", "KB_ROOT": r}, nil
}

// TestTheGuardSaysASnapshotNoReadCorrected: the fault the guard is for is a snapshot taken wrong
// with no read after it (as when the registry was read before the workspaces were served). The
// registry here is read once more with the workspace's variables missing, and nothing asks for a
// read: the polls compare what the index holds, and say it.
func TestTheGuardSaysASnapshotNoReadCorrected(t *testing.T) {
	m, db := open(t)
	root := realTemp(t)
	writeAll(t, root, kbRootFiles)
	var wrong atomic.Bool
	m.SetTodoStores(func(ctx context.Context) (TodoRegistry, error) {
		r, _ := servedVars(m, effectiveOwn)(ctx)
		if wrong.Load() {
			delete(r.Vars, root)
		}
		return r, nil
	})
	if _, err := m.Add(context.Background(), workspace.Spec{Name: "kb", Root: root}); err != nil {
		t.Fatal(err)
	}
	w, _ := m.Get("kb")
	if got := w.(*view).VarsDisagree(); got != "" {
		t.Fatalf("vars_disagree %q while the registry is right", got)
	}
	wrong.Store(true)
	if _, err := m.readTodoStores(); err != nil { // a read nothing compares after
		t.Fatal(err)
	}
	eventually(t, "the polls saying KB_ROOT", func() bool { return strings.Contains(w.(*view).VarsDisagree(), "KB_ROOT") })
	saidOnce(t, db, "kb")
}

// TestAWorkspaceServedDuringAReadIsNotSaidToDisagree: a read under way when a workspace is added
// was not given the workspace (TodoRoots listed before it was served), so its snapshot holds none of
// the workspace's variables, and its comparison, made with the workspace served, sees them differ
// once. The Add's own read then agrees: nothing is said, no event is logged.
func TestAWorkspaceServedDuringAReadIsNotSaidToDisagree(t *testing.T) {
	m, db := open(t)
	root := realTemp(t)
	writeAll(t, root, kbRootFiles)
	vars := servedVars(m, effectiveOwn)
	var hold atomic.Bool
	inside, proceed := make(chan struct{}), make(chan struct{})
	m.SetTodoStores(func(ctx context.Context) (TodoRegistry, error) {
		r, err := vars(ctx) // the served workspaces, listed now
		if hold.CompareAndSwap(true, false) {
			close(inside)
			select {
			case <-proceed:
			case <-time.After(10 * time.Second):
			}
		}
		return r, err
	})
	if err := m.OpenAll(); err != nil {
		t.Fatal(err)
	}
	hold.Store(true)
	m.TodoStoresChanged() // a read, under way while the workspace is added
	<-inside
	added := make(chan error, 1)
	go func() {
		_, err := m.Add(context.Background(), workspace.Spec{Name: "kb", Root: root})
		added <- err
	}()
	eventually(t, "kb served", func() bool { _, ok := m.Get("kb"); return ok })
	close(proceed)
	if err := <-added; err != nil {
		t.Fatal(err)
	}
	if err := m.TodoStoresSettled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := suspected(m, "kb"); got != "" {
		t.Errorf("a disagreement suspected for kb, %q: the read under way was compared for a workspace it was not given", got)
	}
	if n := disagreeEvents(t, db, "kb"); n != 0 {
		t.Errorf("%d workspace.vars_disagree events for kb, want none", n)
	}
}

// TestAVariableWrittenDuringAReadIsNotSaid: a comparison that sees the todo system answer otherwise
// than the snapshot it just read (a variable written between the two) is not said: the next
// comparison sees them agree. Here Effective answers another KB_ROOT once.
func TestAVariableWrittenDuringAReadIsNotSaid(t *testing.T) {
	m, db := open(t)
	root := realTemp(t)
	writeAll(t, root, kbRootFiles)
	var once atomic.Bool
	effective := func(ctx context.Context, r string) (map[string]string, error) {
		vs, _ := effectiveOwn(ctx, r)
		if once.CompareAndSwap(true, false) {
			vs["KB_ROOT"] = "/written/meanwhile"
		}
		return vs, nil
	}
	m.SetTodoStores(servedVars(m, effective))
	if _, err := m.Add(context.Background(), workspace.Spec{Name: "kb", Root: root}); err != nil {
		t.Fatal(err)
	}
	once.Store(true)
	m.TodoStoresChanged()
	if err := m.TodoStoresSettled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if once.Load() {
		t.Fatal("the read compared nothing: this cell would show nothing")
	}
	eventually(t, "the next comparison agreeing", func() bool { return suspected(m, "kb") == "" })
	w, _ := m.Get("kb")
	if got := w.(*view).VarsDisagree(); got != "" {
		t.Errorf("vars_disagree %q, want none", got)
	}
	if n := disagreeEvents(t, db, "kb"); n != 0 {
		t.Errorf("%d workspace.vars_disagree events for kb, want none", n)
	}
}

// TestAWorkspaceConfiguredThroughASymlinkResolvesItsVariables: the todo system names a workspace's
// variables by its root as configured, here a link; its documents are looked up by where the root
// leads on the disk. The variables are the workspace's under both spellings, so its $KB_ROOT links
// resolve, and the guard finds the index and workspace.vars agreeing.
func TestAWorkspaceConfiguredThroughASymlinkResolvesItsVariables(t *testing.T) {
	m, _ := open(t)
	root := realTemp(t)
	writeAll(t, root, kbRootFiles)
	link := filepath.Join(realTemp(t), "kb-link")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("no symlink here: %v", err)
	}
	m.SetTodoStores(servedVars(m, effectiveOwn))
	if _, err := m.Add(context.Background(), workspace.Spec{Name: "kb", Root: link}); err != nil {
		t.Fatal(err)
	}
	if _, vars := m.storeAt(filepath.Join(root, "notes", "n.md")); vars.Get("KB_ROOT") != link {
		t.Fatalf("a document where the link leads: KB_ROOT %q, want %q", vars.Get("KB_ROOT"), link)
	}
	indexed(t, m, "kb", 2)
	if ls := noteLinks(t, m, "kb"); !allResolved(ls) {
		t.Errorf("after the first pass: %+v, want both links resolved", ls)
	}
	if got := suspected(m, "kb"); got != "" {
		t.Errorf("a disagreement suspected for kb: %q", got)
	}
}

// TestARetargetedLinkResolvesWhereItLeadsNow: a workspace configured through a link is served
// again (its patterns set) after the link was pointed at another folder. Both opens succeed, so
// only where the root leads changed: the registry is read again before the new first pass, which
// resolves with the workspace's variables under the new folder, and none are left under the old
// one. Setting the patterns with the link unchanged asks for no read (the control).
func TestARetargetedLinkResolvesWhereItLeadsNow(t *testing.T) {
	m, _ := open(t)
	first, second := realTemp(t), realTemp(t)
	writeAll(t, first, kbRootFiles)
	writeAll(t, second, kbRootFiles)
	writeAll(t, second, map[string]string{"notes/b.md": "See [the ADR]($KB_ROOT/adrs/a.md).\n"})
	link := filepath.Join(realTemp(t), "kb-link")
	if err := os.Symlink(first, link); err != nil {
		t.Skipf("no symlink here: %v", err)
	}
	m.SetTodoStores(servedVars(m, effectiveOwn))
	if _, err := m.Add(context.Background(), workspace.Spec{Name: "kb", Root: link}); err != nil {
		t.Fatal(err)
	}
	indexed(t, m, "kb", 2)
	asked := m.storesWant.Load()
	if err := m.SetPatterns(context.Background(), "kb", workspace.DefaultInclude(), workspace.DefaultExclude()); err != nil {
		t.Fatal(err)
	}
	if got := m.storesWant.Load(); got != asked {
		t.Errorf("a restart with the link unchanged asked for %d reads of the registry, want none", got-asked)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(second, link); err != nil {
		t.Fatal(err)
	}
	if err := m.SetPatterns(context.Background(), "kb", workspace.DefaultInclude(), workspace.DefaultExclude()); err != nil {
		t.Fatal(err)
	}
	if _, vars := m.storeAt(filepath.Join(second, "notes", "b.md")); vars.Get("KB_ROOT") != link {
		t.Fatalf("as the restart returns, a document where the link leads now: KB_ROOT %q, want %q", vars.Get("KB_ROOT"), link)
	}
	if _, vars := m.storeAt(filepath.Join(first, "notes", "n.md")); vars.Get("KB_ROOT") != "" {
		t.Errorf("a document where the link led before: KB_ROOT %q, want none", vars.Get("KB_ROOT"))
	}
	indexed(t, m, "kb", 3)
	w, _ := m.Get("kb")
	ls, err := w.Index().Store().Links(context.Background(), "notes/b.md", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ls) != 1 || !ls[0].Resolved || ls[0].Path != "adrs/a.md" {
		t.Errorf("the new note's links: %+v, want its $KB_ROOT link resolved to adrs/a.md", ls)
	}
}
