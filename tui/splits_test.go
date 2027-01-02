package tui

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	tuicore "github.com/yongjohnlee80/golib/tui"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
	widgetcore "github.com/yongjohnlee80/golib/tui/widget/core"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
	"github.com/yongjohnlee80/golib/tui/widget/htmlview"
	widgettable "github.com/yongjohnlee80/golib/tui/widget/table"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// splitRunning is a program with splits, a.md and b.md open in it, a.md on the page.
func splitRunning(t *testing.T) *running {
	t.Helper()
	return splitRunningOn(t, startDaemon(t, map[string][]string{"kb": {"a.md", "# A\n\nalpha\n", "b.md", "# B\n\nbeta\n"}}).sock)
}

// splitRunningOn is splitRunning on the daemon at sock, whose kb has both files.
func splitRunningOn(t *testing.T, sock string) *running {
	t.Helper()
	p := standInProduct(t)
	p.Splits = true
	r := runTUI(t, NewSession(sock, nil).As(standInName).NoOlder(), productOptions(Options{}, p))
	r.waitWithin(t, "the workspace", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.entered && r.h.luaPrefsRead }) })
	for _, p := range []string{"b.md", "a.md"} {
		r.openByPicker(t, p)
		r.waitFile(t, p)
	}
	return r
}

// shownFiles is each split's file, column by column: "a.md/b.md c.md" is two in the first column. The page's has
// a * behind it.
func shownFiles(r *running) string {
	return onLoop(r, func() string {
		var cols []string
		for _, c := range r.h.arrangement {
			var rows []string
			for _, row := range c.Rows {
				s := r.h.splitNamed(strings.TrimSuffix(row.Key, splitPaneSuffix))
				name := s.buf.file.path
				if s == r.h.split {
					name += "*"
				}
				rows = append(rows, name)
			}
			cols = append(cols, strings.Join(rows, "/"))
		}
		return strings.Join(cols, " ")
	})
}

func (r *running) split(t *testing.T, verb string) {
	t.Helper()
	if err := onLoop(r, func() error { return r.h.core.RunCommand(verb) }); err != nil {
		t.Fatalf(":%s: %v", verb, err)
	}
}

// TestTheSplitsOpenAndClose: each split takes the keyboard with its file, a file chosen goes into the split with
// the keyboard, and a closed split gives it to the one above it, else to its left, else to the next. The last one
// stays, and no file closes with a split.
func TestTheSplitsOpenAndClose(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	want := func(after, files string) {
		t.Helper()
		if got := shownFiles(r); got != files {
			t.Fatalf("after %s: %q, want %q", after, got, files)
		}
	}
	want("the start", "a.md*")
	r.split(t, "vs")
	want(":vs", "a.md a.md*")
	onLoop(r, func() bool { r.h.showBuffer(r.h.bufferOf(feature.FileRef{WS: "kb", Path: "b.md"})); return true })
	want("b.md chosen", "a.md b.md*")
	r.split(t, "sp")
	want(":sp", "a.md b.md/b.md*")
	onLoop(r, func() bool { r.h.nextSplit(); return true })
	want("the next split", "a.md* b.md/b.md")
	if got := onLoop(r, func() string { return r.h.file.path }); got != "a.md" {
		t.Errorf("the page's file is %q, want a.md, the split's", got)
	}
	onLoop(r, func() bool { r.h.nextSplit(); r.h.nextSplit(); return true })
	r.split(t, "q")
	want(":q", "a.md b.md*")
	r.split(t, "clo")
	want(":clo", "a.md*")
	if n := onLoop(r, func() int { return len(r.h.buffers) }); n != 2 {
		t.Errorf("%d files are open after the splits closed, want the 2 there were", n)
	}
	r.split(t, "q") // the last one: it quits
	select {
	case <-r.s.Quit():
	case <-time.After(daemonWait):
		t.Error(":q in the last split doesn't quit")
	}
}

// TestOneFileInTwoSplits: typing in one shows in the other, whose cursor stays at its text; the file is unsaved
// once, its undo is one, and what is yanked in one split is put in the other.
func TestOneFileInTwoSplits(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	onLoop(r, func() bool { r.h.core.SetLine(2, 1); return true })
	r.split(t, "vs")
	onLoop(r, func() bool { r.h.core.SetLine(0, 0); return true })
	counts := func() [2]uint64 {
		return onLoop(r, func() [2]uint64 { return [2]uint64{uint64(r.h.pageVersion), r.h.active.buf.Changes()} })
	}
	was := counts()
	r.typeInEditor(t, "new\n")
	if is := counts(); is[0]-was[0] != is[1]-was[1] || is == was { // the split beside it says nothing of its own
		t.Errorf("the page counted %d edits, and its text %d", is[0]-was[0], is[1]-was[1])
	}
	type seen struct {
		first, second string
		line, col     int
		dirty         bool
	}
	now := func() seen {
		return onLoop(r, func() seen {
			s := r.h.splits[0]
			l, c := s.core.Line()
			return seen{s.core.Value(), r.h.core.Value(), l, c, s.buf.file.dirty}
		})
	}
	if got, text := now(), "new\n# A\n\nalpha\n"; got != (seen{text, text, 3, 1, true}) {
		t.Errorf("after typing above it: %+v", got)
	}
	onLoop(r, func() bool { r.h.core.SetRegister("kept", false); r.h.nextSplit(); return true })
	if text := onLoop(r, func() string { text, _ := r.h.core.Register(); return text }); text != "kept" {
		t.Errorf("the other split's register holds %q, want what this one yanked", text)
	}
	if got := onLoop(r, func() int { return len(r.h.bufferTabLabels(0)) }); got != 2 {
		t.Errorf("%d tabs, want one for each of the 2 files", got)
	}
}

// TestAFileThatClosesLeavesEverySplit: each split that showed it shows the file used last before it, and none closes.
func TestAFileThatClosesLeavesEverySplit(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	r.split(t, "vs")
	onLoop(r, func() bool { r.h.closeShownBuffer(); return true })
	if got := shownFiles(r); got != "b.md b.md*" {
		t.Errorf("after a.md closed in both: %q", got)
	}
	if n := onLoop(r, func() int {
		return len(slices.DeleteFunc(slices.Clone(r.h.bufRecent), func(b *openBuffer) bool { return slices.Contains(r.h.buffers, b) }))
	}); n != 0 {
		t.Error("the closed file is still among those to go back to")
	}
}

// TestTheSplitsTitles: each split is titled with its file, whichever has the keyboard, also when the empty file that two
// show becomes another by being opened in one of them; the breadcrumb is the page's alone.
func TestTheSplitsTitles(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	titles := func(want ...string) {
		t.Helper()
		got := func() []string {
			return onLoop(r, func() (out []string) {
				for _, s := range r.h.shownSplits() {
					v, _ := r.h.p.Tree().Source(s.source("fileTitle"))
					out = append(out, v.Raw)
				}
				return out
			})
		}
		r.s.WaitFor(t, strings.Join(want, ", "), func(string) bool { return slices.Equal(got(), want) })
	}
	titles("a.md › A")
	r.split(t, "vs")
	titles("a.md", "a.md › A")
	onLoop(r, func() bool { r.h.showBuffer(r.h.bufferOf(feature.FileRef{WS: "kb", Path: "b.md"})); return true })
	titles("a.md", "b.md › B")
	onLoop(r, func() bool { r.h.nextSplit(); return true })
	titles("a.md › A", "b.md")
	onLoop(r, func() bool {
		r.h.onlySplit()
		for _, b := range slices.Clone(r.h.buffers) {
			r.h.dropBuffer(b)
		}
		return true
	})
	r.split(t, "vs")
	draft := onLoop(r, func() string { return r.h.fileTitle(*r.h.file) })
	titles(draft, draft)
	r.openByPicker(t, "a.md")
	r.waitFile(t, "a.md")
	titles("a.md", "a.md › A")
}

// TestASplitNeedsRoom: where no more fits none opens, and it says so; a smaller window shows the page's split
// alone until there is room again.
func TestASplitNeedsRoom(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	for range mostColumns + 1 {
		r.split(t, "vs")
	}
	n := onLoop(r, func() int { return len(r.h.shownSplits()) })
	if n < 2 || n > mostColumns {
		t.Fatalf("%d splits beside each other after %d tries", n, mostColumns+1)
	}
	if !r.noticed("No room for another split") && !r.noticed("At most") && !strings.Contains(r.s.String(), "No room") && !strings.Contains(r.s.String(), "At most") {
		t.Errorf("nothing says why no further split opened:\n%s", r.s)
	}
	r.s.Backend.InjectResize(80, 24)
	r.s.WaitFor(t, "one split alone", func(string) bool { return onLoop(r, func() bool { return r.h.panes.Alone() }) })
	if got := onLoop(r, func() string { return r.h.panes.Current() }); got != onLoop(r, func() string { return r.h.split.pane() }) {
		t.Errorf("alone is %q, want the page's", got)
	}
}

// TestANarrowPageWidensForASplit: a page kept narrower than two splits by its ruler gets wider for the second one
// where the screen has room, and closes it again where it hasn't.
func TestANarrowPageWidensForASplit(t *testing.T) {
	t.Parallel()
	for width, want := range map[int]string{100: "a.md a.md*", 80: "a.md*"} {
		r := splitRunning(t)
		r.s.Backend.InjectResize(width, 30)
		onLoop(r, func() bool { r.h.prefs.ruler = 50; r.h.syncPageWidth(); return true })
		r.s.WaitFor(t, "the narrow page, in the middle of the new screen", func(string) bool {
			return onLoop(r, func() bool {
				w, ok := r.h.shownWindow("", "editorWindow")
				return ok && w.at.W == r.h.pageWidth && w.at.X == (width-w.at.W)/2
			})
		})
		r.split(t, "vs")
		if want == "a.md*" {
			r.waitStatus(t, "No room for another split")
		}
		r.s.WaitFor(t, "the splits that fit", func(string) bool {
			return shownFiles(r) == want && !onLoop(r, func() bool { return r.h.panes.Alone() })
		})
	}
}

// TestASessionKeepsItsSplits: what a session keeps of the arrangement brings it back, in another window and without
// the split of a file that is gone.
func TestASessionKeepsItsSplits(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	r.split(t, "vs")
	onLoop(r, func() bool { r.h.showBuffer(r.h.bufferOf(feature.FileRef{WS: "kb", Path: "b.md"})); return true })
	r.split(t, "sp")
	type kept struct {
		cols  []layoutColumn
		files []*openBuffer
	}
	k := onLoop(r, func() kept {
		at := map[*openBuffer]int{}
		for i, b := range r.h.buffers {
			at[b] = i
		}
		return kept{r.h.layoutSplits(at), slices.Clone(r.h.buffers)}
	})
	a, b := onLoop(r, func() *openBuffer { return r.h.splits[0].buf }), onLoop(r, func() *openBuffer { return r.h.active })
	r.split(t, "only")
	if got := shownFiles(r); got != "b.md*" {
		t.Fatalf("after :only %q", got)
	}
	onLoop(r, func() bool { r.h.openSplits(k.cols, k.files, b); return true })
	if got := shownFiles(r); got != "a.md b.md/b.md*" {
		t.Errorf("the keyboard, back in the second split of one file: %q", got)
	}
	r.split(t, "only")
	onLoop(r, func() bool { r.h.openSplits(k.cols, k.files, a); return true })
	if got := shownFiles(r); got != "a.md* b.md/b.md" {
		t.Errorf("the splits brought back: %q", got)
	}
	r.split(t, "only")
	bad := []layoutColumn{{Share: 0, Rows: []layoutRow{{Share: 1, File: k.cols[0].Rows[0].File}}}, {Share: math.NaN(), Rows: []layoutRow{{Share: -1, File: k.cols[1].Rows[0].File}, {File: k.cols[1].Rows[1].File}}}}
	onLoop(r, func() bool { r.h.openSplits(bad, k.files, b); return true })
	if got := shownFiles(r); got != "a.md b.md*/b.md" {
		t.Errorf("with shares that are none: %q", got)
	}
	r.split(t, "only")
	gone := slices.Clone(k.files)
	gone[slices.Index(gone, a)] = nil
	onLoop(r, func() bool { r.h.openSplits(k.cols, gone, b); return true })
	if got := shownFiles(r); got != "b.md/b.md*" {
		t.Errorf("without a.md: %q", got)
	}
}

// TestARearrangementThatIsRefused leaves what was shown, with the keyboard in it.
func TestARearrangementThatIsRefused(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	got := onLoop(r, func() bool { return r.h.arrangeSplits(widgetcore.Arrangement{{Share: -1}}) })
	if files := shownFiles(r); got || files != "a.md*" {
		t.Errorf("taken: %v, and %q is shown", got, files)
	}
}

// TestSplitsThatAReloadBuildsAnew: each has its file and its place; what is typed in one
// is in both splits that show the file.
func TestSplitsThatAReloadBuildsAnew(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	r.split(t, "vs")
	onLoop(r, func() bool { r.h.showBuffer(r.h.bufferOf(feature.FileRef{WS: "kb", Path: "b.md"})); return true })
	r.split(t, "sp")
	files := shownFiles(r)
	type was struct {
		panes   *widgetcore.Panes
		editors []editorWidget
	}
	now := func() was {
		return onLoop(r, func() was {
			w := was{panes: r.h.panes}
			for _, s := range r.h.splits {
				w.editors = append(w.editors, s.editor)
			}
			return w
		})
	}
	before := now()
	if err := onLoop(r, func() error {
		first := fmt.Sprintf("minimumHeight: %d\n", splitMinHeight) // with one child more the panes are made anew
		next := bytes.Replace(r.h.layoutSrc, []byte(first), []byte(first+"            Text { id: onePane; text: \"\" }\n"), 1)
		if _, err := r.h.p.Reload(next); err != nil {
			return err
		}
		r.h.reloaded(next)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	after := now()
	if before.panes == after.panes {
		t.Fatal("the reload left the panes as they were: this holds nothing")
	}
	t.Logf("the editors made anew: %v", !slices.Equal(before.editors, after.editors))
	// the keyboard is in the first, where golib puts it when what had it is gone
	if got := shownFiles(r); got != "a.md* b.md/b.md" || files != "a.md b.md/b.md*" {
		t.Errorf("after the reload %q is shown, and %q was", got, files)
	}
	onLoop(r, func() bool { r.h.goSplit(r.h.splits[2]); return true })
	r.typeInEditor(t, "anew ")
	if texts := onLoop(r, func() [2]string { return [2]string{r.h.splits[1].core.Value(), r.h.splits[2].core.Value()} }); texts[0] != texts[1] || !strings.Contains(texts[0], "anew") {
		t.Errorf("what was typed is in the two splits as %q", texts)
	}
	for i := range 3 {
		if ok := onLoop(r, func() bool {
			ed, found := tuidecl.FindAs[editorWidget](r.h.p, r.h.splits[i].id)
			return found && ed == r.h.splits[i].editor && r.h.panes.Current() == r.h.split.pane()
		}); !ok {
			t.Errorf("split %d isn't bound to what is on the screen", i+1)
		}
	}
}

// TestAWrittenSplitCloses: :wq in one of several splits saves its file and closes the split; the file stays open, and
// the program goes on.
func TestAWrittenSplitCloses(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	beside(t, r, "b.md")
	r.typeInEditor(t, "new ")
	r.waitTyped(t)
	r.split(t, "wq")
	r.waitSave(t, "b.md saved and its split closed", func() bool { return shownFiles(r) == "a.md*" })
	b := bufferOn(r, "b.md")
	if b == nil || onLoop(r, func() bool { return b.file.dirty || !strings.Contains(b.buf.Value(), "new ") }) {
		t.Errorf("b.md after :wq: %v", b)
	}
}

// TestASplitsPageSaysOnceWhatItRefuses: each split's HTML page is its own, and what it doesn't load is said once for
// each split's file; an empty split says nothing.
func TestASplitsPageSaysOnceWhatItRefuses(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	beside(t, r, "b.md")
	onLoop(r, func() bool {
		for i, src := range []string{"https://one.example/a.png", "https://two.example/b.png", "https://none.example/c.png"} {
			r.h.refusedIn(r.h.splits[i], src)
			r.h.refusedIn(r.h.splits[i], src+"?again")
		}
		return true
	})
	r.s.WaitFor(t, "a word from each split with a file", func(string) bool { return r.said("one.example") > 0 && r.said("two.example") > 0 })
	if r.said("none.example") > 0 || r.said("?again") > 0 {
		t.Error("a split without a file spoke, or one said it twice")
	}
	page := htmlview.NewHTMLView()
	s := &pageSplit{editor: pageEditor{page: page}}
	onLoop(r, func() bool { r.h.linkPage(s); return true })
	if got, ok := s.pageView(s.editor); !ok || got != page {
		t.Errorf("the split's page is %v", got)
	}
}

// TestTheFilesAProgramMakes read and list as the files that are there do.
func TestTheFilesAProgramMakes(t *testing.T) {
	const name, text = "dialogs/SplitsCard.qml", "Item {}\n"
	files := productFiles{FS: qmlFiles, title: "Stand-in", made: func() map[string]string { return map[string]string{name: text} }}
	f, err := files.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	info, err2 := f.Stat()
	if string(b) != text || err != nil || err2 != nil {
		t.Fatalf("read %q: %v, %v", b, err, err2)
	}
	if info.Name() != path.Base(name) || info.Size() != int64(len(text)) || info.IsDir() || !info.Mode().IsRegular() || !info.ModTime().IsZero() || info.Sys() != nil {
		t.Errorf("its info: %v", info)
	}
	listed, err := fs.ReadDir(files, path.Dir(name))
	there, err2 := fs.ReadDir(qmlFiles, path.Dir(name))
	if err != nil || err2 != nil || len(listed) != len(there)+1 || !slices.ContainsFunc(listed, func(e fs.DirEntry) bool { return e.Name() == path.Base(name) }) {
		t.Errorf("%d files listed beside %d: %v, %v", len(listed), len(there), err, err2)
	}
}

// TestALayoutWithoutSplitsIsAsItWas: one split changes nothing in main.qml, and six have their own ids.
func TestALayoutWithoutSplitsIsAsItWas(t *testing.T) {
	src := MainQML(false)
	if got := withSplits(src, 1); string(got) != string(src) {
		t.Error("one split changes the layout")
	}
	six := string(withSplits(src, mostSplits))
	for i := range mostSplits {
		id := splitID(i)
		for _, want := range []string{"id: " + id + "\n", "id: " + id + splitPaneSuffix + "\n", `App.edited("` + id + `")`, `split: "` + id + `"`} {
			if strings.Count(six, want) != 1 {
				t.Errorf("%q stands %d times in the layout of six", strings.TrimSpace(want), strings.Count(six, want))
			}
		}
	}
	if n := strings.Count(six, "\n                        focus: true"); n != 1 {
		t.Errorf("%d editors start with the keyboard, want the first alone", n)
	}
}

// TestTheSplitsKeys: with Vim's keys Ctrl+W opens the splits' card, whose keys split, go on and close; with a text
// editor's keys it picks the workspace, and SPC | splits. SPC's card lists the splits'.
func TestTheSplitsKeys(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	ctrlW := tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: 'w', Mods: tuicore.ModCtrl}
	files := func(want string) {
		t.Helper()
		r.s.WaitFor(t, want, func(string) bool { return shownFiles(r) == want })
	}
	r.keys(t, ctrlW)
	r.s.WaitForText(t, "split right")
	r.keys(t, key('v'))
	files("a.md a.md*")
	r.keys(t, ctrlW, key('h'))
	files("a.md* a.md")
	r.keys(t, tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: 'l', Mods: tuicore.ModCtrl}) // as to a panel
	files("a.md a.md*")
	r.keys(t, ctrlW, key('q'))
	files("a.md*")
	onLoop(r, func() bool { r.h.toggleKeymap(); return true })
	r.keys(t, tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: ' ', Mods: tuicore.ModCtrl})
	r.s.WaitForText(t, "splits…")
	r.keys(t, key('|'))
	files("a.md a.md*")
	r.keys(t, ctrlW)
	r.s.WaitFor(t, "the workspaces", func(sc string) bool {
		return !strings.Contains(sc, "split right") && strings.Contains(strings.ToLower(sc), "workspace")
	})
}

// TestAutoDocHasNoSplits: AutoDoc's own program has none of the splits' commands, keys, menu rows or words, and Ctrl+W
// picks the workspace.
func TestAutoDocHasNoSplits(t *testing.T) {
	h := newHost(NewSession("unused", nil), Options{})
	t.Cleanup(h.cancel)
	_ = h.options(Options{})
	if len(h.splits) != 1 {
		t.Errorf("AutoDoc has %d splits", len(h.splits))
	}
	if _, ok := h.keys.Card(splitCard); ok {
		t.Error("AutoDoc has the splits' card")
	}
	own := (splitKeys{h}).Catalog()
	for _, e := range own {
		if h.cat.Lookup(e.ID) != nil {
			t.Errorf("AutoDoc has the command %s", e.ID)
		}
	}
	layout, help := string(h.layoutSrc), helpText(h.keys, h.cat, h.plugins.pluginLetters)
	for name := range (splitKeys{h}).Commands() {
		if strings.Contains(layout, name+"(") {
			t.Errorf("AutoDoc's layout calls %s", name)
		}
	}
	for _, word := range []string{"pagePanes", splitCard, "onActivated: App.splitKey()"} {
		if strings.Contains(layout, word) {
			t.Errorf("AutoDoc's layout has %q", word)
		}
	}
	if !strings.Contains(layout, "onActivated: App.pickWorkspace()") || !strings.Contains(help, "Ctrl+W      switch workspace") {
		t.Error("Ctrl+W doesn't pick the workspace, by the layout or by F1")
	}
	for _, word := range []string{own[0].Title, own[1].Title, "THE SPLITS' CARD"} {
		if strings.Contains(help, word) {
			t.Errorf("F1 in AutoDoc speaks of %q", word)
		}
	}
}

// beside is a program with a.md on the left and p on the page at its right.
func beside(t *testing.T, r *running, p string) {
	t.Helper()
	r.split(t, "vs")
	onLoop(r, func() bool { r.h.openPath(p); return true })
	r.waitFile(t, p)
	if got := shownFiles(r); got != "a.md "+p+"*" {
		t.Fatalf("beside a.md: %q", got)
	}
}

// TestAScriptsEditInAnotherSplit: an agent's or a script's edit of the file in the split without the keyboard is
// that file's, told once, and the page's stays as it was; its frontmatter's fault is said in its own frame.
func TestAScriptsEditInAnotherSplit(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	beside(t, r, "b.md")
	a := bufferOn(r, "a.md")
	passes := 0 // over the tabs: as many for one edit as an edit of the page's file makes
	onLoop(r, func() bool { r.h.seams.labelsResolved = func() { passes++ }; return true })
	if err := onLoop(r, func() error {
		_, err := r.h.editorFor(a).Replace(editor.TextRange{}, "---\ntype: [\n---\n")
		r.h.bufferEdited(a)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got := onLoop(r, func() [2]bool { return [2]bool{a.file.dirty, r.h.file.dirty} })
	if got != [2]bool{true, false} {
		t.Errorf("a.md unsaved %v and the page's %v; want the edited one alone", got[0], got[1])
	}
	beside := onLoop(r, func() int { n := passes; passes = 0; return n })
	if page := onLoop(r, func() int {
		_, err := r.h.core.Replace(editor.TextRange{}, "x")
		r.h.keep(err)
		return passes
	}); beside == 0 || beside != page {
		t.Errorf("one edit beside the page is told with %d passes over the tabs, one of the page with %d", beside, page)
	}
	r.s.WaitFor(t, "the fault in a.md's own frame", func(string) bool {
		return onLoop(r, func() bool { return len(r.h.splits[0].fmDiagnostics) > 0 && len(r.h.split.fmDiagnostics) == 0 })
	})
}

// TestASchemaThatChangesChecksEverySplit: a workspace's other schema checks the file of each split, the page's or not.
func TestASchemaThatChangesChecksEverySplit(t *testing.T) {
	t.Parallel()
	bad := "---\ntype: [\n---\n"
	r := splitRunningOn(t, startDaemon(t, map[string][]string{"kb": {"a.md", bad, "b.md", bad}}).sock)
	beside(t, r, "b.md")
	both := func(string) bool {
		return onLoop(r, func() bool { return len(r.h.splits[0].fmDiagnostics) > 0 && len(r.h.splits[1].fmDiagnostics) > 0 })
	}
	r.s.WaitFor(t, "the fault of each file", both)
	onLoop(r, func() bool {
		r.h.showDiagnosticsIn(r.h.splits[0], nil)
		r.h.showDiagnosticsIn(r.h.splits[1], nil)
		r.h.applyEvents([]peerEvent{{kind: "workspace.schema", workspace: "kb", client: "another"}})
		return true
	})
	r.s.WaitFor(t, "each file checked again", both)
}

// TestAFaultTypedBeforeTheKeyboardLeaves is said in the split that it was typed in, which the keyboard left before
// the pause was over.
func TestAFaultTypedBeforeTheKeyboardLeaves(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	beside(t, r, "b.md")
	onLoop(r, func() bool {
		_, err := r.h.core.Replace(editor.TextRange{}, "---\ntype: [\n---\n")
		r.h.nextSplit()
		return err == nil
	})
	r.s.WaitFor(t, "the fault in b.md's frame", func(string) bool {
		return onLoop(r, func() bool { return len(r.h.splits[1].fmDiagnostics) > 0 && len(r.h.splits[0].fmDiagnostics) == 0 })
	})
}

// TestOneTableInTwoSplits: a CSV file in two splits is a table in each, and a cell edited in either is the file's.
func TestOneTableInTwoSplits(t *testing.T) {
	t.Parallel()
	r := splitRunningOn(t, startManagedIncluding(t, map[string]string{"kb": fileDir(t, "a.md", "# A\n", "b.md", "# B\n", "c.csv", "h,v\na,1\n")}, tableInclude).sock)
	onLoop(r, func() bool { r.h.openPath("c.csv"); return true })
	r.waitFile(t, "c.csv")
	r.split(t, "vs")
	table := func(i int) *widgettable.TableDocument {
		return onLoop(r, func() *widgettable.TableDocument {
			tb, _ := r.h.splits[i].editor.(*editor.Editor).DocumentView().(*widgettable.TableDocument)
			return tb
		})
	}
	if _, cells := onLoop(r, func() editorWidget { return r.h.editor }).(*editor.Editor); !cells {
		t.Skip("the window's table is its own")
	}
	first, second := table(0), table(1)
	if first == nil || second == nil || first == second {
		t.Fatalf("the tables are %p and %p, want one for each split", first, second)
	}
	type typed struct {
		split int
		key   rune
		want  string
	}
	for _, c := range []typed{{1, '9', "h,v\na9,1\n"}, {0, '7', "h,v\na97,1\n"}} {
		onLoop(r, func() bool { r.h.goSplit(r.h.splits[c.split]); return true })
		r.keys(t, enter(), key(c.key), enter())
		r.s.WaitFor(t, "the cell in the file", func(string) bool { return r.editorText() == c.want })
		for i, tb := range []*widgettable.TableDocument{first, second} {
			cell := strings.TrimSuffix(strings.Split(c.want, "\n")[1], ",1")
			r.s.WaitFor(t, "the cell in both tables", func(string) bool { return onLoop(r, func() string { return tb.Core().Cell(0, 0) }) == cell })
			_ = i
		}
	}
}

// TestAFileReadAgainInAnotherSplit: a file that changed on disk is read again in the split without the keyboard, and
// the page keeps its file, its text and the keyboard.
func TestAFileReadAgainInAnotherSplit(t *testing.T) {
	t.Parallel()
	r := splitRunning(t)
	beside(t, r, "b.md")
	a := bufferOn(r, "a.md")
	onLoop(r, func() bool { r.h.show(a, "kb", "a.md", "# New\n", "v2", false); return true })
	got := onLoop(r, func() [3]string { return [3]string{r.h.splits[0].core.Value(), r.h.file.path, r.h.core.Value()} })
	if got != [3]string{"# New\n", "b.md", "# B\n\nbeta\n"} {
		t.Errorf("a.md's split has %q; the page is %q with %q", got[0], got[1], got[2])
	}
	r.typeInEditor(t, "x")
	if got := r.editorText(); !strings.HasPrefix(got, "x# B") {
		t.Errorf("the keys went elsewhere: the page is %q", got)
	}
}
