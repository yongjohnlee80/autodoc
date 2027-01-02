package tui

import (
	"path"
	"strings"

	"github.com/yongjohnlee80/golib/tui/widget/table"
)

// A CSV OR TSV FILE'S TABLE (docs/decisions/editor.md#csv-and-tsv-files-as-editable-tables): its
// Rendered view is an editable table, in the GUI's editor and in the terminal's. Each such buffer
// has its own TableDocument, made when the buffer is first shown and kept with the editor that shows it
// (pageSplit.tables), over that editor's core: an editor shows one buffer at a time, and a table is the
// document view only while its own buffer is shown (documentFor), so it reads that buffer's text and its
// edits are that buffer's, undone as typing is. Ctrl+T shows the text; Raw is always the text.

// tableComma is the separator of a table file's records: ',' for .csv, '\t' for .tsv; 0 for any
// other file.
func tableComma(p string) rune {
	switch strings.ToLower(path.Ext(p)) {
	case ".csv":
		return ','
	case ".tsv":
		return '\t'
	}
	return 0
}

// newTable is a table over the page's editor: the GUI's drawn in pixels (newTableDocument). An edit
// dropped by a change under it says so.
func (h *Host) newTable(comma rune) *table.TableDocument {
	return newTableDocument(h.editor, h.core, comma,
		table.TableRowNumbers(true), // each row's number in a gutter
		table.TableOnEditDropped(func() { h.notify(h.tr("autodoc.notice.tabledoc.the_table_changed_the_edit_was_dropped")) }),
		table.TableOnPasteClipped(func() { h.notify(h.tr("autodoc.notice.tabledoc.the_paste_was_cut_off_at_the_table_s_edge")) }))
}
