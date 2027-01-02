package tui

import (
	"github.com/yongjohnlee80/golib/tui/style"
	"github.com/yongjohnlee80/golib/tui/widget/editor"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE FEATURES' MARKS (feature.Marks) are kept by golib's editor buffers, which draw them and move them
// with the text. The host adds who a buffer is: marks are of one file, read as one kind.

// markRoles are the roles' looks, the highest first (feature.RoleError and on), by the theme's tokens: a
// theme's change recolours the marks, and no feature is asked.
func markRoles() []editor.MarkRole {
	role := func(name string, c style.Token, under bool) editor.MarkRole {
		look := style.New().Foreground(c)
		return editor.MarkRole{Name: name, Sign: look, Note: look, Range: look.Underline(under)}
	}
	return []editor.MarkRole{
		role(feature.RoleError, style.TokenError, true),
		role(feature.RoleBreakpoint, style.TokenAccent, true),
		role(feature.RoleWarning, style.TokenWarning, true),
		role(feature.RoleInfo, style.TokenPrimary, true),
		role(feature.RoleHint, style.TokenTextMuted, true),
		role(feature.RoleRemoved, style.TokenError, false),
		role(feature.RoleChanged, style.TokenWarning, false),
		role(feature.RoleAdded, style.TokenSuccess, false),
	}
}

// showMarks has the page's editor draw marks, with a column for their signs when the program asks for one.
func (h *Host) showMarks(ed editorWidget) {
	if e, ok := ed.(editor.MarkShower); ok {
		e.SetMarkRoles(markRoles())
		e.SetSignColumn(h.product != nil && h.product.SignColumn)
	}
}

// SetMarks sets owner's marks on buffer b.N, when it is still b, and its text the one version counts.
func (c core) SetMarks(owner string, b feature.Buffer, version uint64, m feature.Marks) bool {
	open := c.h.bufferNumbered(b.N)
	if open == nil {
		return false
	}
	now := c.h.bufferAs(open)
	if !sameBuffer(b, now) {
		return false
	}
	c.h.dropOldMarks() // another feature's, set for what the buffer was before
	at := func(p feature.Pos) editor.Place { return editor.Place{Line: p.Line, Byte: p.Col} }
	var out editor.Marks
	for _, g := range m.Gutter {
		out.Signs = append(out.Signs, editor.Sign{Line: g.Line, Text: g.Sign, Role: g.Role})
	}
	for _, r := range m.Ranges {
		out.Ranges = append(out.Ranges, editor.Range{From: at(r.From), To: at(r.To), Role: r.Role})
	}
	for _, n := range m.Inline {
		out.Notes = append(out.Notes, editor.Note{Line: n.Line, Text: n.Text, Role: n.Role})
	}
	if !open.buf.SetMarks(owner, version, out) {
		return false
	}
	open.marked = &now // not b, whose path may not have been known: a later change of it must be seen
	return true
}

// sameBuffer reports whether now is the buffer marks were made for: a path that has become known since
// makes it no other.
func sameBuffer(was, now feature.Buffer) bool {
	if was.Abs == "" {
		now.Abs = ""
	}
	return was == now
}

// dropOldMarks clears the marks of each buffer that is another file or kind than they were set for. One
// whose path has become known is known by it from here on.
func (h *Host) dropOldMarks() {
	for _, b := range h.buffers {
		if b.marked == nil {
			continue
		}
		if now := h.bufferAs(b); sameBuffer(*b.marked, now) {
			b.marked = &now
		} else {
			b.buf.ClearMarks()
			b.marked = nil
		}
	}
}
