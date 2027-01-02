package tui

import (
	"net/url"
	"path"
	"path/filepath"
	"strings"

	tuicore "github.com/yongjohnlee80/golib/tui"
	"github.com/yongjohnlee80/golib/tui/widget/htmlview"
	widgettable "github.com/yongjohnlee80/golib/tui/widget/table"

	"github.com/yongjohnlee80/autodoc/core/kind"
)

// AN HTML FILE OPENED RAW (docs/decisions/editor.md#html-files-open-raw-or-simplified): its own
// bytes in the editor, editable and saved through the *_raw verbs. Under --gui the editor's
// Rendered view is the page itself: golib's HTMLView, declared in main.qml as the Editor's
// HTMLDocumentView and turned on here for the file, off for any other. Ctrl+T flips between the
// source and the page; the page's links open as the preview pane's do (htmlLink), and its images
// load from the file's folder.

// documentSwitch is an editor whose Rendered view can be its document view: golib's gui Editor.
type documentSwitch interface{ SetRenderedDocument(on bool) }

// setRenderedDocument turns the editor's document view on or off for its Rendered view: a page or
// a table drawn over the text (on), or the text itself (off). A test's docSwitch stands in for it.
func (h *Host) setRenderedDocument(on bool) {
	if h.docSwitch != nil {
		h.docSwitch(on)
		return
	}
	if ds, ok := h.editor.(documentSwitch); ok {
		ds.SetRenderedDocument(on)
	}
}

// documentComponent is an editor with a document view, reached as a component: the gui Editor's
// HTMLView, named without a gui type.
type documentComponent interface{ DocumentComponent() tuicore.Component }

// pageView is the editor's own document view, an HTMLView; false for an editor without one (a
// terminal's). It is kept as first read, at the editor's start: a CSV buffer's table takes the
// document view's place while it is shown (tabledoc.go), and the page comes back for an HTML file.
func (h *Host) pageView() (*htmlview.HTMLView, bool) { return h.split.pageView(h.editor) }

// pageView is the document view of ed, the split's editor.
func (s *pageSplit) pageView(ed editorWidget) (*htmlview.HTMLView, bool) {
	if s.doc != nil {
		return s.doc, true
	}
	dc, ok := ed.(documentComponent)
	if !ok {
		return nil, false
	}
	v, ok := dc.DocumentComponent().(*htmlview.HTMLView)
	if ok {
		s.doc = v
	}
	return v, ok
}

// documentFor turns the page on for a raw HTML file under --gui and off for anything else, before
// the editor is given the file's text, and points its images at the file's folder when that
// changes.
func (h *Host) documentFor(ws, p string, raw bool) {
	h.split.refusedNoted = false // another document: what its page refuses is said again
	h.tellNoteFile(ws, p, raw)
	page := raw && h.native()
	var table *widgettable.TableDocument
	if comma := tableComma(p); comma != 0 && !raw && h.active != nil && p != "" {
		table = h.split.tableOf(h.active, func() *widgettable.TableDocument { return h.newTable(comma) })
	}
	v, hasPage := h.pageView()
	switch {
	case table != nil:
		setDocumentView(h.editor, table)
	case page && hasPage:
		setDocumentView(h.editor, v)
	}
	h.setRenderedDocument(table != nil || page)
	if !page || !hasPage {
		return
	}
	if root, base := h.resourcesFor(ws, p); root+"\x00"+base != h.split.docDir {
		h.split.docDir = root + "\x00" + base
		v.SetImageResolver(htmlview.DirResources(root, base))
	}
}

// tellNoteFile tells the window the open note's file (Options.NoteFile) before its text reaches
// the editor: the Rendered view lays the note's embeds out from its folder. A buffer switch tells it
// before the editor takes the buffer, since the editor lays the visible blocks of a buffer it has
// shown before at once, and nothing lays them again when the note changes after.
func (h *Host) tellNoteFile(ws, p string, raw bool) {
	if h.noteFile == nil {
		return
	}
	note := ""
	if p != "" && !raw && h.resolver().Of(p) == kind.Markdown {
		note = h.pathOnDisk(ws, p)
	}
	h.noteFile(h.split.id, note)
}

// resourcesFor is where a page's stylesheets and images are read from
// (docs/decisions/editor.md#where-a-pages-stylesheets-and-images-come-from): a workspace file's
// from the workspace's folder, its paths read against its own folder, so a corpus reaches its
// shared ../assets; a file outside every workspace's from its own folder alone, where ../ is
// refused. Adding a folder as a workspace is how a user lets its pages reach above themselves.
func (h *Host) resourcesFor(ws, p string) (root, base string) {
	if ws == "" {
		return filepath.Dir(p), ""
	}
	root = h.rootOf(ws)
	if base = path.Dir(p); base == "." {
		base = ""
	}
	return root, base
}

// resourceRefused is a page's report of a stylesheet or image its resolver refused: said once per
// document, saying why.
func (h *Host) resourceRefused(src string) { h.refusedIn(h.split, src) }

func (h *Host) refusedIn(s *pageSplit, src string) {
	if s.refusedNoted || s.buf == nil {
		return
	}
	s.refusedNoted = true
	h.notify(refusalNotice(h.trf, src, s.buf.file.ws))
}

// refusalNotice says why a page's src was not loaded: a web or file: address, an absolute path, a
// path out of the workspace (ws), or out of a file's own folder outside every workspace, which is
// the one adding the folder as a workspace answers. It is in trf's language (h.trf).
func refusalNotice(trf func(string, ...any) string, src, ws string) string {
	src = strings.TrimSpace(src)
	u, err := url.Parse(src)
	switch {
	case err != nil:
		return trf("autodoc.notice.htmldoc.a_resource_the_page_names_is_not_loaded", src)
	case u.Scheme != "" || u.Host != "" || strings.HasPrefix(src, "//"):
		return trf("autodoc.notice.htmldoc.web_and_file_addresses_in_a_page_are_not_loaded", src)
	case strings.HasPrefix(u.Path, "/"):
		return trf("autodoc.notice.htmldoc.absolute_paths_in_a_page_are_not_loaded", src)
	case ws != "":
		return trf("autodoc.notice.htmldoc.resources_outside_the_workspace_are_not_loaded", ws, src)
	}
	return trf("autodoc.notice.htmldoc.resources_outside_this_file_s_folder_are_not_loa", src)
}

// linkPage gives the split's page its links, once its editor is built: they open as the preview pane's do,
// against the folder of the open file, which is the split's: a click gives it the keyboard first.
func (h *Host) linkPage(s *pageSplit) {
	if v, ok := s.pageView(s.editor); ok {
		v.SetOnLink(h.htmlLink)
		v.SetOnRefused(func(src string) { h.refusedIn(s, src) })
	}
}
