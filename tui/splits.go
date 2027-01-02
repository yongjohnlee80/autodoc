package tui

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/yongjohnlee80/golib/highlight"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
	widgetcore "github.com/yongjohnlee80/golib/tui/widget/core"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
)

// SPLITS — the page as several editors side by side, in a program with Product.Splits: up to three columns,
// one or two splits in each. main.qml has an editor for each split from the start (splitlayout.go), so opening
// and closing one moves no widget, and an editor keeps its cursor and its scroll while others come and go.
//
// Every action is of the split with the keyboard, the page. A file is open once, however many splits show it:
// its text, its undo and its tab are one. Closing a split closes no file.

const (
	splitTabs  = "pageTabs"
	splitPanes = "pagePanes"

	mostColumns = 3
	mostRows    = 2
	mostSplits  = mostColumns * mostRows
)

// attachSplit binds the split's editor to the host, as the one editor of a program without splits is.
func (h *Host) attachSplit(s *pageSplit) {
	h.showMarks(s.editor)
	s.core.SetJumps(h.jumps, h.jumpTo) // Ctrl+O and Ctrl+I walk the one list (navigation.go)
	s.core.SetFindHost(h.starFind)     // * and # are the page's find (find.go)
	s.core.SetJumpView(h.jumpView)
	startRendered(s.editor) // the page opens in its Rendered view (rendered_gui.go, rendered_term.go)
	s.core.SetHighlightOverlay(func(line string, semantic []highlight.Span) []highlight.Span {
		if !s.isPage.Load() {
			return nil // the find is the page's
		}
		return markedSpans(&h.findMarks, line, semantic)
	})
	h.cat.Attach(s.core)             // the catalog's verbs on the command line: find is the page's (feature/catalog.go)
	s.core.SetOnEscape(h.escapeFind) // Esc in the page ends its find (find.go)
	h.installEditorMenu(s.editor)    // the stock rows, then related documents and back
	h.linkPage(s)                    // a raw HTML file's page opens its links as the preview pane does
	s.core.ShareRegisters(h.splits[0].core)
	s.isPage.Store(s == h.split)
}

// attachPanes finds the layout's SplitPanes and the row of tabs over them, and arranges what is shown: at the start,
// and after a reload that built them anew.
func (h *Host) attachPanes() error {
	c, _ := h.p.Find(splitPanes)
	panes, ok := tuidecl.PanesOf(c)
	if !ok {
		return errors.New("main.qml declares no SplitPanes with id: " + splitPanes)
	}
	t, _ := h.p.Find(splitTabs)
	strip, ok := tuidecl.TabStripOf(t)
	if !ok {
		return errors.New("main.qml declares no TabStrip with id: " + splitTabs)
	}
	h.splitStrip = strip
	if panes == h.panes {
		return nil
	}
	again := h.panes != nil
	h.panes = panes
	panes.SetOnResized(func(a widgetcore.Arrangement) { h.arrangement = a })
	if h.arrangement == nil {
		h.arrangement = panes.Arrangement()
	}
	if err := panes.Arrange(h.arrangement); err != nil || !again {
		return err
	}
	return h.rebindSplits()
}

// rebindSplits gives each split the editor that a reload built for it, with what it showed, and the keyboard's split
// the page again.
func (h *Host) rebindSplits() error {
	var anew []*pageSplit
	for _, s := range h.splits {
		ed, ok := tuidecl.FindAs[editorWidget](h.p, s.id)
		if !ok {
			return fmt.Errorf("main.qml declares no Editor with id: %s", s.id)
		}
		if ed != s.editor {
			s.editor, s.core = ed, ed.Core()
			clear(s.tables) // of the editor before
			anew = append(anew, s)
		}
	}
	for _, s := range slices.Backward(anew) { // the first last, as at the start
		h.attachSplit(s)
	}
	page := h.split
	for _, s := range append(slices.DeleteFunc(h.shownSplits(), func(s *pageSplit) bool { return s == page }), page) { // the page last
		if slices.Contains(anew, s) && s.buf != nil {
			h.becomePage(s)
			h.putOnPage(s.buf)
		}
	}
	h.becomePage(page)
	h.closeButtons()
	return nil
}

// shownSplits are the splits of the arrangement, column by column; the page alone in a program without.
func (h *Host) shownSplits() []*pageSplit {
	if h.panes == nil {
		return []*pageSplit{h.split}
	}
	var out []*pageSplit
	for _, key := range h.arrangement.Keys() {
		out = append(out, h.splitNamed(strings.TrimSuffix(key, splitPaneSuffix)))
	}
	return out
}

// splitMany is whether the page is split.
func (h *Host) splitMany() bool { return h.panes != nil && len(h.arrangement.Keys()) > 1 }

// placeOf is where the split is in the arrangement.
func (h *Host) placeOf(s *pageSplit) (col, row int) {
	for i, c := range h.arrangement {
		if j := slices.IndexFunc(c.Rows, func(r widgetcore.PaneRow) bool { return r.Key == s.pane() }); j >= 0 {
			return i, j
		}
	}
	return 0, 0
}

// becomePage has what reads the page read s, and nothing else.
func (h *Host) becomePage(s *pageSplit) {
	h.split.isPage.Store(false)
	s.isPage.Store(true)
	h.split, h.editor, h.core = s, s.editor, s.core
	h.active, h.file = s.buf, &s.buf.file
	h.cat.Use(s.core)
	if h.panes != nil {
		h.panes.SetCurrent(s.pane())
	}
}

// useSplit makes s the page: the split that took the keyboard. No text is set and no cursor moves.
func (h *Host) useSplit(s *pageSplit) {
	left := h.split
	if s == left || s.buf == nil {
		return
	}
	h.emitLua("leave", h.bufferInfo(h.active))
	left.core.SetCurrentMatch(editor.TextRange{})
	h.becomePage(s)
	if left.buf != nil {
		h.checkSoon(left, 0) // a fault typed just before is said there still
	}
	left.core.InvalidateHighlightPaint() // the find's words are marked in the page alone
	s.core.InvalidateHighlightPaint()
	h.shownFirst(h.active)
	h.readPage()
	h.showPage()
	h.htmlPaneNoteChanged()
	h.syncBuffers()
	h.emitLua("enter", h.bufferInfo(h.active))
}

// goSplit gives s the keyboard.
func (h *Host) goSplit(s *pageSplit) {
	h.useSplit(s)
	h.keep(h.focusPage())
}

// splitFocused is the keyboard come into an editor, or gone from it: by a click, a key or the host.
func (h *Host) splitFocused(id string, active bool) {
	if active {
		h.useSplit(h.splitNamed(id))
	}
}

// arrangeSplits shows a. false is one that was refused: what was shown still is.
func (h *Host) arrangeSplits(a widgetcore.Arrangement) bool {
	if err := h.panes.Arrange(a); err != nil {
		h.keep(err)
		return false
	}
	h.arrangement = a.Clone()
	h.panes.SetCurrent(h.split.pane()) // it may be new in the arrangement, which alone may have a current one
	h.set("App.splitMany", h.splitMany())
	h.closeButtons()
	h.syncPageWidth()
	h.syncBufferTabs()
	return true
}

// closeButtons puts an × on each split's frame while there are several: it closes that split.
func (h *Host) closeButtons() {
	var ops []widgetcore.WindowOperation
	if h.splitMany() {
		ops = []widgetcore.WindowOperation{widgetcore.WindowClose}
	}
	for _, s := range h.splits {
		c, _ := h.p.Find(s.pane())
		frame, ok := c.(*widgetcore.Box)
		if !ok {
			continue
		}
		frame.SetWindowControls(ops)
		frame.SetOnWindowControl(func(widgetcore.WindowOperation) {
			if s.buf != nil {
				h.useSplit(s)
				h.closeSplit()
			}
		})
	}
}

// freeSplit is a split that shows nothing; nil when all are shown.
func (h *Host) freeSplit() *pageSplit {
	if i := slices.IndexFunc(h.splits, func(s *pageSplit) bool { return s.buf == nil }); i >= 0 {
		return h.splits[i]
	}
	return nil
}

// openSplit splits the page: the same file at the same place in a new split to its right, or under it, which
// takes the keyboard. It halves the one it came from.
func (h *Host) openSplit(under bool) {
	if h.panes == nil {
		return
	}
	s, a := h.freeSplit(), h.arrangement.Clone()
	col, row := h.placeOf(h.split)
	switch {
	case s == nil, under && len(a[col].Rows) == mostRows, !under && len(a) == mostColumns:
		h.say(h.trf("autodoc.notice.splits.no_more", mostColumns, mostRows))
		return
	case under:
		half := a[col].Rows[row].Share / 2
		a[col].Rows[row].Share = half
		a[col].Rows = slices.Insert(a[col].Rows, row+1, widgetcore.PaneRow{Key: s.pane(), Share: half})
	default:
		half := a[col].Share / 2
		a[col].Share = half
		a = slices.Insert(a, col+1, widgetcore.PaneColumn{Share: half, Rows: []widgetcore.PaneRow{{Key: s.pane(), Share: 1}}})
	}
	fits := h.panes.Fits(a)
	before, widens := h.pageCanWiden()
	if !fits && !widens {
		h.say(h.tr("autodoc.notice.splits.no_room"))
		return
	}
	line, c := h.core.Line()
	h.fillSplit(s, h.active)
	h.core.SetLine(line, c)
	h.arrangeSplits(a)
	h.keep(h.focusPage())
	if !fits {
		h.closeWithoutRoom(s, before, roomLooks)
	}
}

// The page is wider with a layout that comes soon, by as much as there is room for: it is looked at so often.
const (
	roomPause = 50 * time.Millisecond
	roomLooks = 20
)

// closeWithoutRoom closes s, which was opened in the hope of a wider page, when the page has grown, or hasn't in
// all its looks, and there still is no room. before is how wide the page was.
func (h *Host) closeWithoutRoom(s *pageSplit, before, looks int) {
	h.after(roomPause, func() {
		if s.buf == nil || !h.panes.Alone() {
			return
		}
		if w, _ := h.pageCanWiden(); w == before && looks > 1 {
			h.closeWithoutRoom(s, before, looks-1)
			return
		}
		page := h.split // the keyboard may be in another by now
		h.useSplit(s)
		h.closeSplit()
		if page != s {
			h.goSplit(page)
		}
		h.say(h.tr("autodoc.notice.splits.no_room"))
	})
}

// pageCanWiden is how wide the page's window is, and whether it is as wide as its columns of text make it now, not
// as the space for it does: with another column it may be wider.
func (h *Host) pageCanWiden() (now int, can bool) {
	w, ok := h.shownWindow("", "editorWindow")
	return w.at.W, ok && w.at.W >= h.pageWidth
}

// fillSplit makes s, which showed nothing, the page, with b in it.
func (h *Host) fillSplit(s *pageSplit, b *openBuffer) {
	left := h.split
	left.core.InvalidateHighlightPaint()
	s.buf = b
	h.becomePage(s)
	h.putOnPage(b)
}

// closeSplit closes the page's split; its file stays open. The keyboard goes to the split above it, else to the
// one left of it, else to the next. The last one doesn't close.
func (h *Host) closeSplit() {
	if !h.splitMany() {
		h.say(h.tr("autodoc.notice.splits.the_last"))
		return
	}
	a := h.arrangement.Clone()
	col, row := h.placeOf(h.split)
	gone, next := h.split, ""
	switch rows := a[col].Rows; {
	case len(rows) > 1:
		to := max(row-1, 0)
		if row == 0 {
			to = 1
		}
		a[col].Rows[to].Share += rows[row].Share
		next = rows[to].Key
		a[col].Rows = slices.Delete(a[col].Rows, row, row+1)
	default:
		to := col - 1
		if col == 0 {
			to = 1
		}
		a[to].Share += a[col].Share
		next = a[to].Rows[0].Key
		a = slices.Delete(a, col, col+1)
	}
	h.goSplit(h.splitNamed(strings.TrimSuffix(next, splitPaneSuffix)))
	h.arrangeSplits(a)
	h.emptySplit(gone)
}

// emptySplit lets go of what a split that is shown no more showed.
func (h *Host) emptySplit(s *pageSplit) {
	s.buf = nil
	s.fmGen++
	s.core.SetBuffer(editor.NewBuffer())
	clear(s.tables)
	if p := h.notePageOf(s.editor); p != nil {
		p.noRenderer()
	}
}

// onlySplit closes every split but the page's.
func (h *Host) onlySplit() {
	if !h.splitMany() {
		return
	}
	others := slices.DeleteFunc(h.shownSplits(), func(s *pageSplit) bool { return s == h.split })
	h.arrangeSplits(widgetcore.Arrangement{{Share: 1, Rows: []widgetcore.PaneRow{{Key: h.split.pane(), Share: 1}}}})
	for _, s := range others {
		h.emptySplit(s)
	}
	h.keep(h.focusPage())
}

// nextSplit gives the keyboard to the next split, column by column, and after the last to the first.
func (h *Host) nextSplit() {
	shown := h.shownSplits()
	h.goSplit(shown[(slices.Index(shown, h.split)+1)%len(shown)])
}

// equalSplits gives every column the same width, and the splits of each the same height.
func (h *Host) equalSplits() {
	if !h.splitMany() {
		return
	}
	a := h.arrangement.Clone()
	for i := range a {
		a[i].Share = 1
		for j := range a[i].Rows {
			a[i].Rows[j].Share = 1
		}
	}
	h.arrangeSplits(a)
}

// splitToward is the split next to the page's that way (dirStep's), nil when it is the last there.
func (h *Host) splitToward(dx, dy int) *pageSplit {
	if !h.splitMany() {
		return nil
	}
	col, row := h.placeOf(h.split)
	if col += dx; col < 0 || col >= len(h.arrangement) {
		return nil
	}
	rows := h.arrangement[col].Rows
	if dx != 0 {
		row = min(row, len(rows)-1)
	} else if row += dy; row < 0 || row >= len(rows) {
		return nil
	}
	return h.splitNamed(strings.TrimSuffix(rows[row].Key, splitPaneSuffix))
}

// moveSplit gives the keyboard to the split that way, when there is one.
func (h *Host) moveSplit(dir string) {
	step := dirStep[dir]
	if s := h.splitToward(step.X, step.Y); s != nil {
		h.goSplit(s)
	}
}

// inSplit runs fn with s the page, and gives the page back to the split it was: for what only the page can be
// given, a file say. The keyboard stays where it is.
func (h *Host) inSplit(s *pageSplit, fn func()) {
	page := h.split
	h.useSplit(s)
	fn()
	h.useSplit(page)
}

// followText has the other splits that show b follow its text, which changed, as the page does after a pause:
// the editors have it already; the frontmatter's check and an HTML file's page in the terminal are theirs.
func (h *Host) followText(b *openBuffer) {
	for _, s := range h.shownSplits() {
		if s == h.split || s.buf != b {
			continue
		}
		h.checkSoon(s, validateDelay)
		if p := h.notePageOf(s.editor); p != nil && p.shownHere() {
			gen := s.fmGen
			h.after(editPause, func() {
				if s.fmGen == gen && s.buf == b && p.shownHere() {
					p.render([]byte(b.buf.Value()))
				}
			})
		}
	}
}

// ---- in the session's layout (sessionlayout.go) ----

type layoutColumn struct {
	Share float64     `json:"share"`
	Rows  []layoutRow `json:"rows"`
}

type layoutRow struct {
	Share float64 `json:"share"`
	File  int     `json:"file"`           // which of the layout's files it shows
	Page  bool    `json:"page,omitempty"` // it had the keyboard: two splits may show one file
}

// layoutSplits is the arrangement as a session keeps it: at is where a buffer is among its files. nil for one
// split. A split whose file the session doesn't keep, a draft say, is left out.
func (h *Host) layoutSplits(at map[*openBuffer]int) []layoutColumn {
	if !h.splitMany() {
		return nil
	}
	var out []layoutColumn
	n := 0
	for _, c := range h.arrangement {
		col := layoutColumn{Share: c.Share}
		for _, r := range c.Rows {
			s := h.splitNamed(strings.TrimSuffix(r.Key, splitPaneSuffix))
			if i, ok := at[s.buf]; ok {
				col.Rows = append(col.Rows, layoutRow{Share: r.Share, File: i, Page: s == h.split})
				n++
			}
		}
		if len(col.Rows) > 0 {
			out = append(out, col)
		}
	}
	if n < 2 {
		return nil
	}
	return out
}

// openSplits brings back the splits of a session: files are its files' buffers, nil for one that is gone, and
// shown the one whose split had the keyboard. Whether there is room is the Panes' to see: without it they show
// the page alone until there is.
func (h *Host) openSplits(cols []layoutColumn, files []*openBuffer, shown *openBuffer) {
	if h.panes == nil || h.splitMany() {
		return
	}
	var a widgetcore.Arrangement
	var page *pageSplit
	var filled []*pageSplit
	before, first := h.split, h.split
	for _, c := range cols[:min(len(cols), mostColumns)] {
		col := widgetcore.PaneColumn{Share: shareOf(c.Share)}
		for _, r := range c.Rows[:min(len(c.Rows), mostRows)] {
			if r.File < 0 || r.File >= len(files) || files[r.File] == nil {
				continue
			}
			b, s := files[r.File], first
			if first != nil {
				h.activate(b)
				first = nil
			} else if s = h.freeSplit(); s != nil {
				h.fillSplit(s, b)
				filled = append(filled, s)
			} else {
				continue
			}
			if b == shown && (page == nil || r.Page) {
				page = s
			}
			col.Rows = append(col.Rows, widgetcore.PaneRow{Key: s.pane(), Share: shareOf(r.Share)})
		}
		if len(col.Rows) > 0 {
			a = append(a, col)
		}
	}
	if len(a.Keys()) == 0 {
		return
	}
	if !h.arrangeSplits(a) { // none of them is shown: the keyboard isn't left in one
		h.goSplit(before)
		for _, s := range filled {
			h.emptySplit(s)
		}
		return
	}
	if page != nil {
		h.goSplit(page)
	}
}

// shareOf is a share as a session's file has it; 1 for what is none: nought, less, or no number.
func shareOf(share float64) float64 {
	if !(share > 0) || math.IsInf(share, 0) { // not above 0, no number among it
		return 1
	}
	return share
}
