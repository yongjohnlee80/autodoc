package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	"github.com/yongjohnlee80/golib/tui/widget/editor"
	widgettable "github.com/yongjohnlee80/golib/tui/widget/table"
)

// TestAnEditInAnotherSplitIsItsFiles: with a split beside the page, an edit there is its own file's: that
// file is unsaved, the page's isn't, and the page's text and cursor stay. A script's edit of a file in a
// split is told by that split's editor alone; one of a file in no split is told for it.
func TestAnEditInAnotherSplitIsItsFiles(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "aaa\n", "b.md", "bbb\n", "c.md", "ccc\n"}})
	r := attached(t, d)
	for _, p := range []string{"c.md", "b.md", "a.md"} {
		r.openByPicker(t, p)
		r.waitFile(t, p)
	}
	type told struct{ page, beside, behind bool }
	b, c := bufferOn(r, "b.md"), bufferOn(r, "c.md")
	state := func() told { return told{r.h.file.dirty, b.file.dirty, c.file.dirty} }
	onLoop(r, func() bool { // the layout has one Editor: a second one without a widget stands beside it
		s := newPageSplit("editor2", b)
		s.core = editor.NewEditorCore(editor.CoreBuffer(b.buf))
		r.h.splits = append(r.h.splits, s)
		return true
	})
	got := onLoop(r, func() []told {
		out := []told{state()}
		if r.h.editorFor(b) != r.h.splits[1].core || r.h.splitOf(c) != nil || r.h.splitOf(r.h.active) != r.h.split {
			t.Error("a file's editor is that of the split that shows it, and a file in none has no split")
		}
		r.h.bufferEdited(b) // the split's editor tells of it itself
		out = append(out, state())
		r.h.splitEdited("editor2")
		out = append(out, state())
		r.h.bufferEdited(c)
		out = append(out, state())
		r.h.splitEdited(firstSplit)
		return append(out, state())
	})
	for i, want := range []told{{}, {}, {beside: true}, {beside: true, behind: true}, {true, true, true}} {
		if got[i] != want {
			t.Errorf("step %d: %+v, want %+v", i, got[i], want)
		}
	}
	if name := onLoop(r, func() string { return r.h.splits[1].source("fileTitle") + " " + r.h.split.source("fileTitle") }); name != "App.fileTitle2 App.fileTitle" {
		t.Errorf("the two splits' titles are %s", name)
	}
}

// TestATableIsItsSplits: each split has a table of its own of one CSV file, kept while the file is open.
func TestATableIsItsSplits(t *testing.T) {
	h := newHost(NewSession("unused", nil), Options{})
	h.core, h.editor = editor.NewEditorCore(editor.CoreInitialText("h\n1\n")), editor.NewEditor()
	table := func() *widgettable.TableDocument {
		return h.split.tableOf(h.active, func() *widgettable.TableDocument { return h.newTable(',') })
	}
	first := table()
	h.split = newPageSplit("editor2", h.active)
	h.splits = append(h.splits, h.split)
	second := table()
	if first == second || table() != second || h.splits[0].tables[h.active] != first {
		t.Error("two splits share a file's table, or one makes it twice")
	}
}

// TestTheEditorsNameIsAConstant: "editor" is the id of the first split, and the name of five other things. Each
// is a constant of its own, so that what means the page asks Host.split.
func TestTheEditorsNameIsAConstant(t *testing.T) {
	for _, dir := range []string{".", "feature"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, dir+"/"+e.Name(), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if d, ok := n.(*ast.GenDecl); ok && d.Tok == token.CONST {
					return false
				}
				if l, ok := n.(*ast.BasicLit); ok && l.Value == `"editor"` {
					t.Errorf("%s: \"editor\" as it is: the page's Editor is h.split.id", fset.Position(l.Pos()))
				}
				return true
			})
		}
	}
}
