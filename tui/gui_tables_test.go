//go:build gui

package tui

import (
	"path/filepath"
	"strings"
	"testing"

	guiwidget "github.com/yongjohnlee80/golib/gui/widget"
	tuicore "github.com/yongjohnlee80/golib/tui"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
	"github.com/yongjohnlee80/golib/tui/widget/htmlview"
	widgettable "github.com/yongjohnlee80/golib/tui/widget/table"

	"github.com/yongjohnlee80/autodoc/core/derived"
	"github.com/yongjohnlee80/autodoc/core/registrations"
	serving "github.com/yongjohnlee80/autodoc/internal/daemon"
)

// In the GUI a CSV file opens as its table, drawn in pixels, in the Rendered view the window starts
// in: a cell kept by its keys is the file's text, undone by the editor's own undo key. A raw HTML
// file after it gets the page back as the document view
// (docs/decisions/editor.md#csv-and-tsv-files-as-editable-tables).
func TestACSVFileIsATableInTheGUI(t *testing.T) {
	d := startManagedIncluding(t, map[string]string{"kb": fileDir(t, "a.csv", "h,v\na,1\nb,2\n")}, tableInclude)
	r := runTUI(t, NewSession(d.sock, nil), Options{ProgramOptions: []tuidecl.ProgramOption{tuidecl.WithStyle(GUIStyle(&NoteEmbeds{}))}})
	r.waitAttached(t, "kb")
	page := onLoop(r, func() *htmlview.HTMLView { v, _ := r.h.pageView(); return v })
	if page == nil {
		t.Fatal("the GUI editor has no page view")
	}

	onLoop(r, func() bool { r.h.openPath("a.csv"); return true })
	r.waitFile(t, "a.csv")
	type shown struct {
		view  editor.EditorView
		table *widgettable.TableDocument
		page  bool
	}
	now := func() shown {
		return onLoop(r, func() shown {
			e := r.h.editor.(*guiwidget.Editor)
			tb, _ := e.DocumentComponent().(*widgettable.TableDocument)
			return shown{e.ShownView(), tb, e.DocumentComponent() == tuicore.Component(page)}
		})
	}
	r.s.WaitFor(t, "the table shown", func(string) bool { s := now(); return s.view == editor.ViewRendered && s.table != nil })
	tb := now().table
	if bound := onLoop(r, func() bool { return tb.Table().BoundLayout() != widgettable.TableLayout(tb.Table()) }); !bound {
		t.Fatal("the GUI's table is not laid out in pixels")
	}
	r.keys(t, tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: tuicore.KeyEnter},
		tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: '9', Text: "9"},
		tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: tuicore.KeyEnter})
	r.s.WaitFor(t, "the cell kept", func(string) bool { return r.editorText() == "h,v\na9,1\nb,2\n" })
	undo := onLoop(r, func() tuicore.KeyEvent {
		u := tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: 'u', Text: "u"}
		if act, ok := r.h.core.ActionOf(u); ok && act == editor.ActUndo {
			return u
		}
		return tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: 'z', Mods: tuicore.ModCtrl}
	})
	r.keys(t, undo)
	r.s.WaitFor(t, "undone in the table", func(string) bool { return r.editorText() == "h,v\na,1\nb,2\n" })

	onLoop(r, func() bool {
		r.h.nativeViews = func() bool { return true } // a GUI window: the page is the raw HTML file's Rendered view
		r.h.documentFor("kb", "page.html", true)
		return true
	})
	if s := now(); !s.page || s.table != nil {
		t.Fatalf("a raw HTML file after the table: the page is the document view %v, a table %v", s.page, s.table != nil)
	}
}

// An HTML file's page in a window follows an edit that wasn't typed in it, an agent's or a script's.
func TestAnHTMLPageFollowsAnEditInTheGUI(t *testing.T) {
	reg, err := registrations.New(nil, registrations.Documents(derived.MaxContainer, derived.MaxText))
	if err != nil {
		t.Fatal(err)
	}
	d := startManagedWith(t, map[string]string{"kb": fileDir(t, "a.md", "# A\n")}, serving.Options{Registrations: reg})
	r := runTUI(t, NewSession(d.sock, nil), Options{ProgramOptions: []tuidecl.ProgramOption{tuidecl.WithStyle(GUIStyle(&NoteEmbeds{}))}})
	r.waitAttached(t, "kb")
	onLoop(r, func() bool { r.h.nativeViews = func() bool { return true }; return true })
	path := filepath.Join(fileDir(t, "p.html", "<h1>Pantry</h1>\n"), "p.html")
	r.openHTMLAnswer(t, path, "raw")
	r.waitOpen(t, "", path)
	page := func(has string) func(string) bool {
		return func(string) bool {
			return onLoop(r, func() bool {
				v, ok := r.h.pageView()
				return ok && v.Visible() && strings.Contains(string(v.Source()), has)
			})
		}
	}
	r.s.WaitFor(t, "the file's page", page("Pantry"))
	if err := onLoop(r, func() error { _, err := r.h.core.Replace(editor.TextRange{}, "<p>flour</p>\n"); return err }); err != nil {
		t.Fatal(err)
	}
	r.s.WaitFor(t, "the edit on the page", page("flour"))
}

// In the GUI the table's paste is the window's: the paste key's PasteEvent reaches the focused
// table in the editor's document view and fills cells from the cursor's; the row numbers show.
// (The window turning the platform's paste key into that PasteEvent is golib gui's, window.go.)
func TestAPasteReachesTheTableInTheGUI(t *testing.T) {
	d := startManagedIncluding(t, map[string]string{"kb": fileDir(t, "a.csv", "h,v\na,1\nb,2\n")}, tableInclude)
	r := runTUI(t, NewSession(d.sock, nil), Options{ProgramOptions: []tuidecl.ProgramOption{tuidecl.WithStyle(GUIStyle(&NoteEmbeds{}))}})
	r.waitAttached(t, "kb")
	onLoop(r, func() bool { r.h.openPath("a.csv"); return true })
	r.waitFile(t, "a.csv")
	table := func() *widgettable.TableDocument {
		return onLoop(r, func() *widgettable.TableDocument {
			tb, _ := r.h.editor.(*guiwidget.Editor).DocumentComponent().(*widgettable.TableDocument)
			return tb
		})
	}
	r.s.WaitFor(t, "the table shown", func(string) bool { return table() != nil })
	tb := table()
	if !onLoop(r, func() bool { return tb.Core().RowNumbers() }) {
		t.Fatal("the row numbers are off")
	}
	r.keys(t, tuicore.PasteEvent{Text: "\"two\nlines\"\tz"})
	r.s.WaitFor(t, "the paste in the table", func(string) bool { return r.editorText() == "h,v\n\"two\nlines\",z\nb,2\n" })
}
