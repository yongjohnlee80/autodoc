// Package tree is the project's tree: its folder as the disk has it, each folder read when it is first
// opened and read again as it changes.
package tree

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yongjohnlee80/autodoc/autocode/project"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
)

const (
	panelID = "project"
	viewID  = "projectTree"
)

// Tree is the tree, a feature and the project's first follower. It has one top row, the project's
// folder: what is open under a row stays open as that row's folder is read again.
type Tree struct {
	c     feature.Core
	cur   *project.Current
	model *tuidecl.TreeListModel
	read  map[string]*folder // the folders read and still in the tree, by path
	disk  *watcher           // of the project shown; nil with none
}

// folder is a folder the tree has read.
type folder struct {
	seq     uint64 // its readings: only the latest lands
	entries []entry
	read    bool // entries are what it held once
	watch   *watch
}

// entry is one thing in a folder.
type entry struct {
	path string
	dir  bool // a folder, or a link to one
}

// New is the tree of cur's project. It follows cur's moves.
func New(c feature.Core, cur *project.Current) *Tree {
	t := &Tree{c: c, cur: cur, model: tuidecl.NewTreeListModel("key", "label"), read: map[string]*folder{}}
	t.model.OnFetch = func(ix tuidecl.Index) { t.load(t.model.Key(ix)) }
	t.root()
	cur.Follow(t)
	return t
}

func (*Tree) Name() string { return "project-tree" }

func (t *Tree) State() map[string]any {
	return map[string]any{"App.projectTree": t.model, "App.projectNone": t.cur.Root() == ""}
}

func (t *Tree) Commands() map[string]feature.Command {
	return map[string]feature.Command{
		"App.toggleProjectTree":    feature.None(t.toggle),
		"App.projectTreeActivated": feature.OneIndex(t.activated),
	}
}

func (t *Tree) Catalog() []feature.Entry {
	return []feature.Entry{feature.Builtin("project.tree", "the project's tree", "App.toggleProjectTree()", t.toggle)}
}

// Keys is the tree's on SPC's card, with the start page's (start.Page.Keys).
func (*Tree) Keys() []feature.Key {
	return []feature.Key{{Card: feature.Leader, Seq: "Shift+E", Show: "E", Does: "its tree", Run: "App.toggleProjectTree()", Group: feature.GroupAgents}}
}

// Cards are none of its own.
func (*Tree) Cards() []feature.Card { return nil }

func (*Tree) Panels() []feature.PanelSpec {
	return []feature.PanelSpec{{ID: panelID, View: viewID, Icon: "▤", Keyboard: true}}
}

func (t *Tree) toggle() { t.c.TogglePanel(panelID) }

// Started shows the tree of the project the window starts on, or that there is none.
func (t *Tree) Started() { t.show() }

// Stopped ends every watch: the program's end, and the project's.
func (t *Tree) Stopped() {
	t.forget("")
	if t.disk != nil {
		t.disk.end()
	}
}

// Leaving never refuses: the tree has nothing to lose.
func (t *Tree) Leaving(project.Project) error { return nil }

// Moved is the tree of the project moved to, shown.
func (t *Tree) Moved(_, _ project.Project) {
	t.root()
	t.c.Set("App.projectNone", t.cur.Root() == "")
	t.show()
}

// show opens the panel when it is not on screen, and the project's folder in it.
func (t *Tree) show() {
	if !t.c.PanelShown(panelID) {
		t.toggle()
	}
	t.c.Post(func() { // once the view has the row
		if t.model.RowCount(nil) == 0 || t.read[t.cur.Root()] != nil {
			return
		}
		if err := t.c.View(viewID, "toggleExpanded", tuidecl.Index{}); err != nil {
			t.c.Failed(t.cur.Root(), err)
		}
	})
}

// root starts again from the project's folder, with nothing read.
func (t *Tree) root() {
	t.Stopped()
	t.disk = nil
	var rows []tuidecl.TreeRow
	if r := t.cur.Root(); r != "" {
		t.disk = newWatcher(r, oneWatch)
		rows = []tuidecl.TreeRow{row(entry{path: r, dir: true})}
	}
	t.model.SetChildren(nil, rows)
}

func row(e entry) tuidecl.TreeRow {
	label := filepath.Base(e.path)
	if e.dir {
		label += "/"
	}
	return tuidecl.TreeRow{Row: feature.RowOf{"key": e.path, "label": label}, HasChildren: e.dir}
}

// load reads the folder at path off the loop, and puts what it holds under its row, if the row is
// still there. A folder read before and unchanged leaves the tree as it is.
func (t *Tree) load(path string) {
	f := t.read[path]
	if f == nil {
		f = &folder{}
		t.read[path] = f
	}
	// the disk is this machine's, so a new connection to the daemon makes no reading stale, and a move of
	// the project drops f itself
	tk := t.c.Ticket(&f.seq, feature.TicketLocal)
	watching, again, disk := f.watch != nil, f.read, t.disk
	type answer struct {
		entries []entry
		watch   *watch
		err     error
	}
	t.c.Go(func(ctx context.Context) any {
		var a answer
		if !watching { // first, so that no change falls between the reading and the watch
			a.watch = disk.folder(ctx, path)
		}
		a.entries, a.err = list(disk.root, path)
		return a
	}, func(v any) {
		a := v.(answer)
		ix, there := t.find(path)
		if !tk.Current() || t.read[path] != f || !there {
			a.watch.end()
			return
		}
		if a.watch != nil {
			f.watch = a.watch
			t.follow(path, f)
		}
		if a.err != nil {
			if again && errors.Is(a.err, fs.ErrNotExist) {
				return // removed: the folder that held it says so
			}
			t.c.Failed(path, a.err)
			a.entries = nil
		}
		if again && slices.Equal(f.entries, a.entries) {
			return
		}
		f.entries, f.read = a.entries, true
		t.forget(path)
		rows := make([]tuidecl.TreeRow, len(a.entries))
		for i, e := range a.entries {
			rows[i] = row(e)
		}
		t.model.SetChildren(&ix, rows) // a folder open under it is opened, and so read, again
	})
}

// follow reads f again after each change in it, while it is the tree's.
func (t *Tree) follow(path string, f *folder) {
	w := f.watch
	t.c.Go(func(context.Context) any { return w.wait() }, func(v any) {
		if t.read[path] != f || f.watch != w {
			return
		}
		if !v.(bool) { // the watch is over: its folder went, or went elsewhere
			f.watch = nil
			w.end()
			t.load(path) // another may be in its place
			return
		}
		t.load(path)
		t.follow(path, f)
	})
}

// forget drops what was read under path, "" being everything, and ends its watches.
func (t *Tree) forget(path string) {
	for p, f := range t.read {
		if path == "" || strings.HasPrefix(p, strings.TrimSuffix(path, string(filepath.Separator))+string(filepath.Separator)) {
			f.watch.end()
			delete(t.read, p)
		}
	}
}

// find is the row of path, from the project's folder down.
func (t *Tree) find(path string) (tuidecl.Index, bool) {
	var parent *tuidecl.Index
	for {
		next := -1
		for r := range t.model.RowCount(parent) {
			k := t.model.Key(tuidecl.Index{Row: r, Parent: parent})
			if k == path {
				return tuidecl.Index{Row: r, Parent: parent}, true
			}
			if strings.HasPrefix(path, strings.TrimSuffix(k, string(filepath.Separator))+string(filepath.Separator)) {
				next = r
				break
			}
		}
		if next < 0 {
			return tuidecl.Index{}, false
		}
		parent = &tuidecl.Index{Row: next, Parent: parent}
	}
}

// activated is Enter on a row: a file opens, and a folder opens or closes.
func (t *Tree) activated(ix tuidecl.Index) error {
	path := t.model.Key(ix)
	if t.model.CanFetchMore(ix) || t.read[path] != nil {
		return t.c.View(viewID, "toggleExpanded", ix)
	}
	t.c.OpenAbsolute(path)
	return nil
}

// readDir is what the folder at path under root holds. It is opened beneath root's: on Windows a folder
// opened by its own path cannot be deleted while it is read. A link that leads out of root is not
// followed so, and is opened by its path.
func readDir(root, path string) ([]fs.DirEntry, error) {
	if rel, err := filepath.Rel(root, path); err == nil {
		if r, err := os.OpenRoot(root); err == nil {
			defer r.Close()
			if d, err := r.Open(rel); err == nil {
				defer d.Close()
				return d.ReadDir(-1)
			}
		}
	}
	return os.ReadDir(path)
}

// list is what the folder at path holds, folders first and each by name, case aside; .git is left out.
func list(root, path string) ([]entry, error) {
	es, err := readDir(root, path)
	if err != nil {
		return nil, err
	}
	out := make([]entry, 0, len(es))
	for _, e := range es {
		if e.Name() == ".git" {
			continue
		}
		x := entry{path: filepath.Join(path, e.Name()), dir: e.IsDir()}
		if e.Type()&fs.ModeSymlink != 0 {
			fi, err := os.Stat(x.path) // a link that leads nowhere is shown as a file
			x.dir = err == nil && fi.IsDir()
		}
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b entry) int {
		if a.dir != b.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(strings.ToLower(a.path), strings.ToLower(b.path)), cmp.Compare(a.path, b.path))
	})
	return out, nil
}
