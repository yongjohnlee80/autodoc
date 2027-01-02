package tui

import (
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/yongjohnlee80/golib/tui/widget/editor"
	"github.com/yongjohnlee80/golib/tui/widget/htmlview"
	"github.com/yongjohnlee80/golib/tui/widget/table"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE PAGE'S SPLITS — the layout's editors, each showing one of the open files. The page is the split with
// the keyboard (Host.split): what reads "the page", "the editor" or "the open file" means that one, through
// Host.editor, Host.core, Host.active and Host.file, which follow it (useSplit). AutoDoc's own layout has one;
// a program with Product.Splits has six, and shows those of its arrangement (splits.go).

// firstSplit is the id of the first split's Editor in main.qml, and of the only one where there is one.
const firstSplit = feature.FirstSplit

// pageSplit is one of the layout's editors: what it shows, and what is its own.
type pageSplit struct {
	id     string // its Editor's id in main.qml
	editor editorWidget
	core   *editor.EditorCore
	buf    *openBuffer // what it shows; nil while it is in no arrangement

	// isPage is whether it is the page, for what paints off the loop
	isPage atomic.Bool

	// its document views (htmldoc.go): doc is the editor's own page view, kept while a table takes its
	// place; docDir the root and base that the page's resources load from; refusedNoted that the page's
	// refused resource was said
	doc          *htmlview.HTMLView
	docDir       string
	refusedNoted bool
	// tables are its CSV and TSV buffers' Rendered views, each made when it is first shown (tabledoc.go). A
	// table writes through its editor, so each split has its own of a file
	tables map[*openBuffer]*table.TableDocument
	// its file's frontmatter check (frontmatter.go): fmGen numbers the checks, the latest wins
	fmGen         uint64
	fmDiagnostics []fmDiagnostic
}

// newPageSplit is the split whose Editor has id in main.qml, showing b.
func newPageSplit(id string, b *openBuffer) *pageSplit {
	return &pageSplit{id: id, buf: b, tables: map[*openBuffer]*table.TableDocument{}}
}

// splitSources are the document's sources that each split has of its own.
var splitSources = []string{"fileTitle", "syntaxDefinition", "diagnosticsShown", "diagnosticsLine"}

// splitID is the id of the i-th split's Editor: editor, editor2, …
func splitID(i int) string {
	if i == 0 {
		return firstSplit
	}
	return firstSplit + strconv.Itoa(i+1)
}

// pane is the id of the split's frame, its key in the Panes.
func (s *pageSplit) pane() string { return s.id + splitPaneSuffix }

const splitPaneSuffix = "Pane"

// source is the document's source for name that is this split's own: App.fileTitle for the first split,
// App.fileTitle2 for editor2.
func (s *pageSplit) source(name string) string {
	return "App." + name + strings.TrimPrefix(s.id, firstSplit)
}

// splitNamed is the split whose Editor has id; the page's for an id that none has.
func (h *Host) splitNamed(id string) *pageSplit {
	if i := slices.IndexFunc(h.splits, func(s *pageSplit) bool { return s.id == id }); i >= 0 {
		return h.splits[i]
	}
	return h.split
}

// splitOf is a split that shows b, the page's first; nil when none does.
func (h *Host) splitOf(b *openBuffer) *pageSplit {
	if b == h.active {
		return h.split
	}
	if i := slices.IndexFunc(h.splits, func(s *pageSplit) bool { return b != nil && s.buf == b }); i >= 0 {
		return h.splits[i]
	}
	return nil
}

// tableOf is b's table in this split, which make makes on first use.
func (s *pageSplit) tableOf(b *openBuffer, make func() *table.TableDocument) *table.TableDocument {
	if s.tables[b] == nil {
		s.tables[b] = make()
	}
	return s.tables[b]
}

// focusPage gives the page's editor the keyboard.
func (h *Host) focusPage() error { return h.p.Call(h.split.id, "forceActiveFocus") }

// The Editors' signals, each with its split's id.

// splitEdited is textChanged: the page's edit, or one of a buffer that another split shows.
func (h *Host) splitEdited(id string) {
	if b := h.splitNamed(id).buf; b != h.active {
		if b != nil { // else a split that shows nothing was emptied
			h.heardEdit(b)
		}
		return
	}
	h.edited()
}

// splitCursorMoved and splitModeChanged are of the page alone: the breadcrumb and the status line are its.
func (h *Host) splitCursorMoved(id string) {
	if h.splitNamed(id) == h.split {
		h.cursorMoved()
	}
}

func (h *Host) splitModeChanged(id string) {
	if h.splitNamed(id) == h.split {
		h.syncMode()
	}
}
