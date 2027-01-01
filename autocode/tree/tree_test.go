package tree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/autocode/project"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/autodoc/tui/feature/featuretest"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
)

// loop is a Core whose loop is the test: what Go began off it is applied by turn, or by until.
type loop struct {
	*featuretest.ScriptedCore
	then chan func()
	held []func()
	hold bool
	conn int // the connection to the daemon: another makes every ticket stale but a local one
	ran  int // how many answers were applied
	ctx  context.Context
}

func (l *loop) Go(fn func(context.Context) any, then func(any)) {
	go func() {
		v := fn(l.ctx)
		select {
		case l.then <- func() { then(v) }:
		case <-l.ctx.Done():
		}
	}()
}

func (l *loop) Ticket(seq *uint64, scope feature.TicketScope) feature.Ticket {
	tk, conn := l.ScriptedCore.Ticket(seq, scope), l.conn
	return feature.NewTicket(func() bool { return tk.Current() && (scope == feature.TicketLocal || l.conn == conn) })
}

func (l *loop) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.After(30 * time.Second); !ok(); {
		select {
		case f := <-l.then:
			if l.hold {
				l.held = append(l.held, f)
			} else {
				f()
				l.ran++
			}
		case <-end:
			t.Fatalf("not reached: %s", what)
		}
	}
}

func (l *loop) UseWorkspace(string) error { return nil }

func mk(t *testing.T, root string, paths ...string) {
	t.Helper()
	for _, p := range paths {
		full := filepath.Join(root, filepath.FromSlash(p))
		if strings.HasSuffix(p, "/") {
			if err := os.MkdirAll(full, 0o700); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func newTree(t *testing.T, root string) (*Tree, *loop, *project.Current) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	l := &loop{ScriptedCore: featuretest.NewScripted(""), then: make(chan func()), ctx: ctx}
	records := project.In(t.TempDir())
	p, err := records.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	cur := records.Hold(p)
	cur.Use(l)
	tr := New(l, cur)
	t.Cleanup(func() { tr.Stopped(); cancel() })
	return tr, l, cur
}

// rows are the names under the row of path, folders with their /.
func (t *Tree) rows(path string) []string {
	ix, ok := t.find(path)
	if !ok {
		return nil
	}
	var out []string
	for r := range t.model.RowCount(&ix) {
		out = append(out, t.model.Data(tuidecl.Index{Row: r, Parent: &ix}, "label").Raw)
	}
	return out
}

func (t *Tree) open(path string) {
	if ix, ok := t.find(path); ok {
		t.model.FetchMore(ix)
	}
}

func real(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// The menu bar's row of panels shows each by its icon: one without is an empty button.
func TestThePanelHasAnIcon(t *testing.T) {
	for _, p := range (&Tree{}).Panels() {
		if p.Icon == "" {
			t.Errorf("the panel %q has no icon", p.ID)
		}
	}
}

// TestAFolderIsReadAsItIsOpened: folders first, each by name, case aside; .git is left out, a link to a
// folder opens as one, and nothing below is read until it is opened. Enter opens a file.
func TestAFolderIsReadAsItIsOpened(t *testing.T) {
	root := real(t)
	mk(t, root, "b.go", "A.go", "zed/deep/x", "Cmd/", ".git/HEAD", ".hidden")
	want := []string{"Cmd/", "zed/", ".hidden", "A.go", "b.go"}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(root, "zed"), filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(root, "lost")); err != nil {
			t.Fatal(err)
		}
		want = []string{"Cmd/", "link/", "zed/", ".hidden", "A.go", "b.go", "lost"}
	}
	tr, l, _ := newTree(t, root)
	tr.open(root)
	l.until(t, "the root read", func() bool { return len(tr.rows(root)) > 0 })
	if got := tr.rows(root); !slices.Equal(got, want) {
		t.Errorf("the project holds %q, want %q", got, want)
	}
	if len(tr.read) != 1 {
		t.Errorf("%d folders were read, want the one opened", len(tr.read))
	}
	file, _ := tr.find(filepath.Join(root, "b.go"))
	dir, _ := tr.find(filepath.Join(root, "Cmd"))
	for _, ix := range []tuidecl.Index{file, dir} {
		if err := tr.activated(ix); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(l.OpenedFiles, []string{":" + filepath.Join(root, "b.go")}) || !slices.Equal(l.Views, []string{viewID + ".toggleExpanded"}) {
		t.Errorf("Enter on a file and on a folder: opened %q, and the view did %q", l.OpenedFiles, l.Views)
	}
}

// TestTheTreeFollowsTheDisk: what comes and goes in a folder that was read is followed; a file only
// written, and one made and gone, change no row; a folder that goes takes its watch, and one that was never opened has none.
func TestTheTreeFollowsTheDisk(t *testing.T) {
	root := real(t)
	mk(t, root, "sub/in", "never/x")
	tr, l, _ := newTree(t, root)
	sub := filepath.Join(root, "sub")
	tr.open(root)
	l.until(t, "the root", func() bool { return len(tr.rows(root)) == 2 })
	tr.open(sub)
	l.until(t, "sub", func() bool { return len(tr.rows(sub)) == 1 })
	resets := 0
	defer tr.model.Subscribe(func(tuidecl.Change) { resets++ })()
	if err := os.WriteFile(filepath.Join(sub, "in"), []byte("written"), 0o600); err != nil {
		t.Fatal(err)
	}
	seq := tr.read[sub].seq
	mk(t, sub, "made")
	if err := os.Remove(filepath.Join(sub, "made")); err != nil { // as an editor's save leaves a folder
		t.Fatal(err)
	}
	l.until(t, "sub being read again", func() bool { return tr.read[sub].seq > seq })
	ran := l.ran
	l.until(t, "what was read applied", func() bool { return l.ran > ran })
	mk(t, sub, "late")
	l.until(t, "late in sub", func() bool { return slices.Equal(tr.rows(sub), []string{"in", "late"}) })
	if resets != 1 {
		t.Errorf("the rows were put anew %d times, want once", resets)
	}
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	l.until(t, "sub gone", func() bool { return slices.Equal(tr.rows(root), []string{"never/"}) })
	if tr.read[sub] != nil || len(tr.read) != 1 {
		t.Errorf("%d folders are kept, want the root alone", len(tr.read))
	}
	if len(l.Failures) != 0 {
		t.Errorf("said to have failed: %q", l.Failures)
	}
}

// TestAWatchedFolderCanBeDeleted: a folder the tree has read, and follows, is deleted right after a change
// was shown, as another program does it. The tree is in no one's way: the same without it is the control.
func TestAWatchedFolderCanBeDeleted(t *testing.T) {
	root := real(t)
	tr, l, _ := newTree(t, root)
	tr.open(root)
	var refused, control []error
	for i := range 30 {
		alone := filepath.Join(t.TempDir(), "alone")
		mk(t, alone, "in", "late")
		if err := os.RemoveAll(alone); err != nil {
			control = append(control, err)
		}
		sub := filepath.Join(root, fmt.Sprintf("sub%d", i))
		mk(t, sub, "in")
		l.until(t, "it listed", func() bool { _, ok := tr.find(sub); return ok })
		tr.open(sub)
		l.until(t, "it read", func() bool { return len(tr.rows(sub)) == 1 })
		mk(t, sub, "late")
		l.until(t, "its change", func() bool { return len(tr.rows(sub)) == 2 })
		if err := os.RemoveAll(sub); err != nil {
			refused = append(refused, err)
			time.Sleep(time.Second)
			if err := os.RemoveAll(sub); err != nil {
				t.Errorf("a second later still: %v", err)
			}
		}
		l.until(t, "it gone", func() bool { _, ok := tr.find(sub); return !ok })
	}
	if len(refused) != 0 {
		t.Errorf("of 30 folders %d could not be deleted at once, and %d with no tree: %v", len(refused), len(control), refused[0])
	}
}

// TestAFolderAboveAnOpenOneIsRenamed: with folders two levels down open in the tree, the one above them is
// renamed by another program, and what is in it goes on being followed under the new name.
func TestAFolderAboveAnOpenOneIsRenamed(t *testing.T) {
	root := real(t)
	mk(t, root, "top/mid/deep/in")
	tr, l, _ := newTree(t, root)
	tr.open(root)
	l.until(t, "the root", func() bool { return len(tr.rows(root)) == 1 })
	open := func(at string) {
		for _, p := range []string{at, filepath.Join(at, "mid"), filepath.Join(at, "mid", "deep")} {
			tr.open(p)
			l.until(t, p, func() bool { return len(tr.rows(p)) == 1 })
		}
	}
	open(filepath.Join(root, "top"))
	if err := os.Rename(filepath.Join(root, "top"), filepath.Join(root, "other")); err != nil {
		t.Fatalf("a folder with others open beneath it: %v", err)
	}
	l.until(t, "the new name", func() bool { return slices.Equal(tr.rows(root), []string{"other/"}) })
	open(filepath.Join(root, "other"))
	mk(t, root, "other/mid/deep/late")
	l.until(t, "a change under it", func() bool {
		return slices.Equal(tr.rows(filepath.Join(root, "other", "mid", "deep")), []string{"in", "late"})
	})
	if len(l.Failures) != 0 {
		t.Errorf("said to have failed: %q", l.Failures)
	}
}

// TestALateAnswerOfAnotherProject: the window moves from a to b, and back, while a folder of a is read.
// Nothing of what was asked before a move is shown after it.
func TestALateAnswerOfAnotherProject(t *testing.T) {
	a, b := real(t), real(t)
	mk(t, a, "of-a")
	mk(t, b, "of-b")
	tr, l, cur := newTree(t, a)
	l.hold = true
	tr.open(a)
	l.until(t, "a's answer in hand", func() bool { return len(l.held) == 1 })
	l.hold = false
	for _, dir := range []string{b, a} {
		ended := false
		cur.Switch(dir, func(err error) {
			if ended = true; err != nil {
				t.Error(err)
			}
		})
		l.until(t, "the move", func() bool { return ended })
		if tr.model.RowCount(nil) != 1 || tr.model.Key(tuidecl.Index{}) != dir {
			t.Errorf("after the move the tree is not %s's", dir)
		}
	}
	l.held[0]()
	if got := tr.rows(a); len(got) != 0 {
		t.Errorf("an answer from before the moves is shown: %q", got)
	}
	tr.open(a)
	l.until(t, "a read again", func() bool { return slices.Equal(tr.rows(a), []string{"of-a"}) })
}

// TestAReconnectLosesNoReading: the daemon's connection is another by the time a folder is read, the
// first time and again after a change. The disk has nothing to do with it: both are shown.
func TestAReconnectLosesNoReading(t *testing.T) {
	root := real(t)
	mk(t, root, "one")
	tr, l, _ := newTree(t, root)
	l.hold = true
	tr.open(root)
	l.until(t, "the first reading", func() bool { return len(l.held) == 1 })
	l.conn++
	l.held[0]()
	if got := tr.rows(root); !slices.Equal(got, []string{"one"}) {
		t.Fatalf("read across a reconnect: %q", got)
	}
	mk(t, root, "two")
	l.until(t, "the change", func() bool { return len(l.held) == 2 })
	l.held[1]()
	l.until(t, "the second reading", func() bool { return len(l.held) >= 3 })
	l.conn++
	for _, f := range l.held[2:] {
		f()
	}
	if got := tr.rows(root); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("read again across a reconnect: %q", got)
	}
}

// TestAFolderPutInAnothersPlace: the project's folder goes and another is made by its name: the tree is
// the new one's, and follows it.
func TestAFolderPutInAnothersPlace(t *testing.T) {
	root := real(t)
	sub := filepath.Join(root, "sub")
	mk(t, root, "sub/old")
	tr, l, _ := newTree(t, sub)
	tr.open(sub)
	l.until(t, "the folder", func() bool { return slices.Equal(tr.rows(sub), []string{"old"}) })
	next := filepath.Join(root, "next")
	mk(t, root, "next/new")
	if err := os.Rename(sub, filepath.Join(root, "away")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, sub); err != nil {
		t.Fatal(err)
	}
	l.until(t, "the other folder", func() bool { return slices.Equal(tr.rows(sub), []string{"new"}) })
	mk(t, sub, "newer")
	l.until(t, "its change", func() bool { return slices.Equal(tr.rows(sub), []string{"new", "newer"}) })
	if len(l.Failures) != 0 {
		t.Errorf("said to have failed: %q", l.Failures)
	}
}

// TestAFolderThatCannotBeRead is said, by name, and opens empty.
func TestAFolderThatCannotBeRead(t *testing.T) {
	root := real(t)
	mk(t, root, "sub/in")
	tr, l, _ := newTree(t, root)
	sub := filepath.Join(root, "sub")
	tr.open(root)
	l.until(t, "the root", func() bool { return len(tr.rows(root)) == 1 })
	// The tree is not to learn of it first: the root's watch ends, and is no longer the tree's, which would
	// read the root again at its end.
	w := tr.read[root].watch
	tr.read[root].watch = nil
	w.end()
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	tr.open(sub)
	l.until(t, "the failure", func() bool { return len(l.Failures) == 1 })
	if !strings.HasPrefix(l.Failures[0], sub) {
		t.Errorf("said %q", l.Failures)
	}
}

var _ feature.Core = (*loop)(nil)
