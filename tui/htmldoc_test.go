package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tuicore "github.com/yongjohnlee80/golib/tui"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
	"github.com/yongjohnlee80/golib/tui/widget/editor"

	"github.com/yongjohnlee80/autodoc/core/derived"
	"github.com/yongjohnlee80/autodoc/core/registrations"
	serving "github.com/yongjohnlee80/autodoc/internal/daemon"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// runHTML is the TUI on a managed daemon that derives HTML, as every build's does (the test
// daemon derives nothing unless told), serving kb; it answers the TUI and kb's root.
func runHTML(t *testing.T) (*running, string) {
	t.Helper()
	reg, err := registrations.New(nil, registrations.Documents(derived.MaxContainer, derived.MaxText))
	if err != nil {
		t.Fatal(err)
	}
	kb := fileDir(t, "a.md", "# A\n")
	d := startManagedWith(t, map[string]string{"kb": kb}, serving.Options{Registrations: reg})
	r := runTUI(t, NewSession(d.sock, nil), Options{})
	r.waitAttached(t, "kb")
	return r, kb
}

// htmldoc_test.go: an HTML file opened Raw or Simplified (htmldoc.go, files.go's load).

// openHTMLAnswer opens abs and answers the question how.
func (r *running) openHTMLAnswer(t *testing.T, abs, how string) {
	t.Helper()
	r.h.p.Post(func() { r.h.openAbsolute(abs) })
	r.s.WaitForText(t, "open an HTML file")
	r.h.p.Post(func() { r.h.openHTMLAs(how) })
}

// TestOpeningAnHTMLFileAsksSimplifiedOrRaw: Simplified opens an HTML file as it always opened, its
// derived text read-only; Raw opens its own bytes, editable, and Ctrl+S saves them; reading it
// again keeps it raw; Cancel leaves the page as it was.
func TestOpeningAnHTMLFileAsksSimplifiedOrRaw(t *testing.T) {
	r, _ := runHTML(t)
	dir := t.TempDir()
	page, other := filepath.Join(dir, "page.html"), filepath.Join(dir, "other.html")
	for p, body := range map[string]string{page: "<h1>Title</h1><p>body</p>\n", other: "<p>other</p>\n"} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	r.openHTMLAnswer(t, page, "simplified")
	r.waitOpen(t, "", page)
	f := r.file()
	if f.raw || f.derived != "HTML" || strings.Contains(r.editorText(), "<h1>") || !onLoop(r, r.h.core.ReadOnly) {
		t.Fatalf("simplified: raw %v, derived %q, read-only %v, text %q", f.raw, f.derived, onLoop(r, r.h.core.ReadOnly), r.editorText())
	}

	r.h.p.Post(r.h.closeFile)
	r.s.WaitFor(t, "closed", func(string) bool { return !r.file().open })
	r.openHTMLAnswer(t, page, "raw")
	r.waitOpen(t, "", page)
	f = r.file()
	if !f.raw || f.derived != "" || r.editorText() != "<h1>Title</h1><p>body</p>\n" || onLoop(r, r.h.core.ReadOnly) {
		t.Fatalf("raw: raw %v, derived %q, read-only %v, text %q", f.raw, f.derived, onLoop(r, r.h.core.ReadOnly), r.editorText())
	}
	r.typeInEditor(t, "<!-- edited -->")
	r.keys(t, decltest.Ctrl('s'))
	waitDisk(t, r, page, "<!-- edited --><h1>Title</h1><p>body</p>\n")

	r.h.p.Post(func() { r.h.load(r.h.file.ws, r.h.file.path, nil) }) // read again: no question
	r.waitStatus(t, "opened "+page)
	if f := r.file(); !f.raw || onLoop(r, func() bool { return r.h.htmlAsk != nil }) {
		t.Errorf("read again: raw %v, asked %v", f.raw, onLoop(r, func() bool { return r.h.htmlAsk != nil }))
	}

	r.openHTMLAnswer(t, other, "cancel")
	r.s.WaitFor(t, "the question closed", func(sc string) bool { return !strings.Contains(sc, "open an HTML file") })
	if f := r.file(); f.path != page || !f.raw {
		t.Errorf("after Cancel the page is %q raw %v, want page.html as it was", f.path, f.raw)
	}
}

// TestARawHTMLFilesPageIsItsRenderedView: under a GUI, a file opened Raw turns the editor's page on
// before its text arrives, and any other file, opened Simplified or not HTML, turns it off; in a
// terminal the window's page stays off and the note page's cell view takes its place, on.
func TestARawHTMLFilesPageIsItsRenderedView(t *testing.T) {
	r, kb := runHTML(t)
	dir := t.TempDir()
	page := filepath.Join(dir, "page.html")
	if err := os.WriteFile(page, []byte("<p>page</p>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var seen []bool
	var textAt []string // the editor's text when the page was switched: never the new file's
	r.h.p.Post(func() {
		r.h.nativeViews = func() bool { return true }
		r.h.docSwitch = func(on bool) { seen = append(seen, on); textAt = append(textAt, r.h.core.Value()) }
	})
	r.openHTMLAnswer(t, page, "raw")
	r.waitOpen(t, "", page)
	r.h.p.Post(func() { r.h.openAbsolute(filepath.Join(kb, "a.md")) })
	r.waitOpen(t, "kb", "a.md")
	r.h.p.Post(r.h.closeFile)
	r.s.WaitFor(t, "closed", func(string) bool { return !r.file().open })
	r.openHTMLAnswer(t, page, "simplified")
	r.waitOpen(t, "", page)
	got := onLoop(r, func() []bool { return append([]bool(nil), seen...) })
	if len(got) < 4 || !got[0] || got[1] || got[2] || got[len(got)-1] {
		t.Fatalf("the page was switched %v, want on for the raw file, then off for a.md, the draft and a simplified open", got)
	}
	if at := onLoop(r, func() string { return textAt[0] }); strings.Contains(at, "<p>page</p>") {
		t.Errorf("the page was turned on after the file's text arrived: %q", at)
	}

	r.h.p.Post(func() { r.h.nativeViews = func() bool { return false } })
	r.h.p.Post(r.h.closeFile)
	r.s.WaitFor(t, "closed", func(string) bool { return !r.file().open })
	// the draft left is a note, which a terminal draws through the editor's own renderer with the
	// page off (notepage.go): the HTML file's switches are counted after it
	r.s.WaitFor(t, "the draft Rendered by the editor, the page off", func(string) bool {
		return renderedByTheEditor(r) && onLoop(r, func() bool { return len(seen) > 0 && !seen[len(seen)-1] })
	})
	r.h.p.Post(func() { seen = nil })
	r.openHTMLAnswer(t, page, "raw")
	r.waitOpen(t, "", page)
	r.s.WaitFor(t, "the raw file's cell page on", func(string) bool {
		return onLoop(r, func() bool {
			e, ok := r.h.editor.(*editor.Editor)
			if !ok || len(seen) == 0 || !seen[len(seen)-1] {
				return false
			}
			_, page := e.DocumentView().(*notePageView)
			return page
		})
	})
}

// TestATerminalDrawsARawHTMLFilesPage (docs/decisions/editor.md#html-files-open-raw-or-simplified):
// in a terminal, an HTML file opened Raw shows its page Rendered, drawn in cells from its own bytes
// (its heading, its table boxed, never its tags); Ctrl+T shows its source and back its page; an edit
// while the page is shown draws it again once typing rests.
func TestATerminalDrawsARawHTMLFilesPage(t *testing.T) {
	r, _ := runHTML(t)
	page := filepath.Join(t.TempDir(), "page.html")
	body := "<h1>Harbour</h1>\n<p>Some <b>bold</b> words.</p>\n<table><tr><th>Boat</th><th>Berth</th></tr><tr><td>Gull</td><td>4</td></tr></table>\n"
	if err := os.WriteFile(page, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r.openHTMLAnswer(t, page, "raw")
	r.waitOpen(t, "", page)
	shown := func() editor.EditorView {
		return onLoop(r, func() editor.EditorView { return r.h.editor.(*editor.Editor).ShownView() })
	}
	r.s.WaitFor(t, "the file's page, Rendered", func(sc string) bool {
		return shown() == editor.ViewRendered && strings.Contains(sc, "Harbour") && strings.Contains(sc, "Gull") && strings.Contains(sc, "┌")
	})
	if sc := r.s.String(); strings.Contains(sc, "<h1>") || strings.Contains(sc, "<td>") {
		t.Fatalf("the page shows the file's tags:\n%s", sc)
	}
	ctrlT := tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: 't', Mods: tuicore.ModCtrl}
	r.keys(t, ctrlT)
	r.s.WaitFor(t, "the source after Ctrl+T", func(sc string) bool { return shown() == editor.ViewRaw && strings.Contains(sc, "<h1>Harbour</h1>") })
	r.keys(t, ctrlT)
	r.s.WaitFor(t, "the page again", func(sc string) bool { return shown() == editor.ViewRendered && !strings.Contains(sc, "<h1>") })
	onLoop(r, func() bool {
		if _, err := r.h.core.Insert(editor.TextPos{}, "<h2>Tides</h2>\n"); err != nil {
			t.Error(err)
		}
		return true
	})
	r.s.WaitFor(t, "the edit drawn", func(sc string) bool { return strings.Contains(sc, "Tides") && !strings.Contains(sc, "<h2>") })
}

// TestTheRenderedViewIsToldTheNotesFile: as a document opens, before its text arrives, the window's
// Rendered view is told the note's file on disk, which its embeds are read beside; any other
// document, a raw HTML file's, tells it there is none.
func TestTheRenderedViewIsToldTheNotesFile(t *testing.T) {
	r, kb := runHTML(t)
	page := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(page, []byte("<p>page</p>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var told []string
	var textAt []string // the editor's text when it was told: never the new file's
	r.h.p.Post(func() {
		r.h.noteFile = func(_, p string) { told = append(told, p); textAt = append(textAt, r.h.core.Value()) }
	})
	r.h.p.Post(func() { r.h.openAbsolute(filepath.Join(kb, "a.md")) })
	r.waitOpen(t, "kb", "a.md")
	r.openHTMLAnswer(t, page, "raw")
	r.waitOpen(t, "", page)
	got := onLoop(r, func() []string { return append([]string(nil), told...) })
	resolved := func(p string) string {
		if q, err := filepath.EvalSymlinks(p); err == nil {
			return q
		}
		return p
	}
	if len(got) < 2 || resolved(got[0]) != resolved(filepath.Join(kb, "a.md")) || got[len(got)-1] != "" {
		t.Fatalf("told %q, want a.md's file, then none for the raw HTML file", got)
	}
	if at := onLoop(r, func() string { return textAt[0] }); at != "" && strings.Contains(at, "# A") {
		t.Errorf("told after the note's text arrived: %q", at)
	}
}

// TestCancellingAnHTMLFileInAnotherWorkspaceStaysPut: the question comes before its workspace is
// entered, so Cancel leaves the workspace and the open file as they were.
func TestCancellingAnHTMLFileInAnotherWorkspaceStaysPut(t *testing.T) {
	r, kb, _, _ := runOutside(t)
	r.h.p.Post(func() { r.h.openAbsolute(filepath.Join(kb, "a.md")) })
	r.waitOpen(t, "kb", "a.md")
	r.h.p.Post(func() { r.h.openRef(feature.FileRef{WS: "notes", Path: "page.html"}, true, nil) })
	r.s.WaitForText(t, "open an HTML file")
	if ws := onLoop(r, func() string { return r.h.ws }); ws != "kb" {
		t.Fatalf("the question was asked in %q, after entering the other workspace", ws)
	}
	r.h.p.Post(func() { r.h.openHTMLAs("cancel") })
	r.s.WaitFor(t, "the question closed", func(sc string) bool { return !strings.Contains(sc, "open an HTML file") })
	if ws, f := onLoop(r, func() string { return r.h.ws }), r.file(); ws != "kb" || !f.open || f.ws != "kb" || f.path != "a.md" {
		t.Errorf("after Cancel: workspace %q, file %s:%s open %v; want kb with a.md as it was", ws, f.ws, f.path, f.open)
	}
}

// TestAPagesResourcesComeFromItsWorkspace: a workspace file's stylesheets and images are read from
// the workspace's folder, against the file's own; an outside file's from its own folder alone; a
// refused one is said once a page, with what to do.
func TestAPagesResourcesComeFromItsWorkspace(t *testing.T) {
	r, kb := runHTML(t)
	at := func(ws, p string) [2]string {
		return onLoop(r, func() [2]string { a, b := r.h.resourcesFor(ws, p); return [2]string{a, b} })
	}
	if got := at("kb", "Aesop/page.html"); got != [2]string{kb, "Aesop"} {
		t.Errorf("a workspace file's: %q, want %q and Aesop", got, kb)
	}
	if got := at("kb", "top.html"); got != [2]string{kb, ""} {
		t.Errorf("a file at the workspace's root: %q", got)
	}
	// a file outside every workspace, at its absolute path on this OS (on a drive on Windows)
	outside := filepath.Join(filepath.VolumeName(t.TempDir())+string(filepath.Separator), "elsewhere", "site")
	if got := at("", filepath.Join(outside, "page.html")); got != [2]string{outside, ""} {
		t.Errorf("an outside file's: %q, want its own folder %q and no base", got, outside)
	}
	said := func(part string) int {
		return onLoop(r, func() int {
			c := 0
			for _, m := range r.h.noticeLog.Items {
				if strings.Contains(m.Text, part) {
					c++
				}
			}
			return c
		})
	}
	// an outside file's page: twice refused, said once; another document in the same folder, said
	// again
	r.h.p.Post(func() {
		r.h.file.ws = ""
		r.h.documentFor("", "/site/a.html", false)
		r.h.resourceRefused("../assets/archive.css")
		r.h.resourceRefused("../assets/x.svg")
	})
	r.s.WaitForText(t, "add the folder as a workspace")
	if n := said("add the folder as a workspace"); n != 1 {
		t.Errorf("one page: said %d times, want once", n)
	}
	r.h.p.Post(func() {
		r.h.documentFor("", "/site/b.html", false)
		r.h.resourceRefused("../assets/archive.css")
	})
	r.s.WaitFor(t, "said for the second page", func(string) bool { return said("add the folder as a workspace") == 2 })
}

// TestRefusalNoticesSayWhy: a refused resource's notice says why, and gives the workspace advice
// only where adding a folder as a workspace would let it load.
func TestRefusalNoticesSayWhy(t *testing.T) {
	for _, c := range []struct{ src, ws, want, not string }{
		{"https://example.com/a.css", "", "web and file: addresses", "workspace"},
		{"file:///etc/a.css", "kb", "web and file: addresses", "workspace"},
		{"//cdn.example/a.js", "", "web and file: addresses", "workspace"},
		{"/abs/a.png", "", "absolute paths", "workspace"},
		{"../../outside.png", "kb", "outside the workspace kb", "add the folder"},
		{"../assets/a.css", "", "add the folder as a workspace", ""},
	} {
		got := refusalNotice(inEnglish{}.Trf, c.src, c.ws)
		if !strings.Contains(got, c.want) || c.not != "" && strings.Contains(got, c.not) || !strings.Contains(got, c.src) {
			t.Errorf("%q in %q: %q, want it to say %q (and not %q)", c.src, c.ws, got, c.want, c.not)
		}
	}
}

// TestTheOpenPreferenceAnswersForTheUser: Preferences' "documents with two views open" answers the
// question once for all: raw opens a document's own bytes, editable, and simplified its text,
// read-only, neither asking; "ask each time" (the default) asks.
func TestTheOpenPreferenceAnswersForTheUser(t *testing.T) {
	r, _ := runHTML(t)
	dir := t.TempDir()
	raw, simple := filepath.Join(dir, "raw.html"), filepath.Join(dir, "simple.html")
	for _, p := range []string{raw, simple} {
		if err := os.WriteFile(p, []byte("<h1>Title</h1><p>body</p>\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if def := onLoop(r, func() string { return r.h.prefs.openAs }); def != "prompt" {
		t.Fatalf("the default is %q, want prompt (ask each time)", def)
	}
	asked := func() bool { return onLoop(r, func() bool { return r.h.htmlAsk != nil }) }

	onLoop(r, func() bool { r.h.choosePrefNamed(prefOpenAs, 1); return true }) // raw
	r.h.p.Post(func() { r.h.openAbsolute(raw) })
	r.waitOpen(t, "", raw)
	if f := r.file(); !f.raw || asked() {
		t.Fatalf("raw by preference: raw %v, asked %v", f.raw, asked())
	}

	onLoop(r, func() bool { r.h.choosePrefNamed(prefOpenAs, 2); return true }) // simplified
	r.h.p.Post(func() { r.h.openAbsolute(simple) })
	r.waitOpen(t, "", simple)
	if f := r.file(); f.raw || f.derived != "HTML" || asked() {
		t.Fatalf("simplified by preference: raw %v, derived %q, asked %v", f.raw, f.derived, asked())
	}

	onLoop(r, func() bool { r.h.choosePrefNamed(prefOpenAs, 0); return true }) // ask each time
	r.h.p.Post(func() { r.h.openAbsolute(raw) })
	r.s.WaitForText(t, "open an HTML file")
	r.h.p.Post(func() { r.h.openHTMLAs("cancel") })
}
