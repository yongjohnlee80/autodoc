package tui

import (
	"strings"

	"github.com/yongjohnlee80/autodoc/tui/explorer"
)

// THE PAGE'S FRAME — its title, and the cursor's moves the features hear: the host's, beside the
// outline that puts the breadcrumb there (outline.go).

// showTitle titles the page's frame: the file's name, then the breadcrumb a feature put there. Each other split's
// has its file's name alone, which may be the page's own.
func (h *Host) showTitle() {
	for _, s := range h.shownSplits() {
		if s != h.split && s.buf != nil {
			h.set(s.source("fileTitle"), h.fileTitle(s.buf.file))
		}
	}
	title := h.fileTitle(*h.file)
	if len(h.crumbs) > 0 {
		title += explorer.CrumbSep + strings.Join(h.crumbs, explorer.CrumbSep)
	}
	h.set(h.split.source("fileTitle"), title)
}

// cursorMoved is the editor's cursor landing elsewhere: the watchers hear it (the breadcrumb follows).
func (h *Host) cursorMoved() {
	h.followCursorInPane()
	line, _ := h.core.Line()
	h.reg.Moved(line, h.cursorBytes())
}
