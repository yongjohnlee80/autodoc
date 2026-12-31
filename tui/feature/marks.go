package feature

// MARKS, AS A FEATURE SETS THEM (Core.SetMarks): what it knows of places in an open buffer. The host has
// the editor draw them (golib's editor.Marks), in the theme's colours.

// Pos is a place in a buffer's text: a line, from 0, and a byte offset in that line.
type Pos struct{ Line, Col int }

// The roles: what a mark means. A feature never names a colour: the theme colours a role. They are in the
// order they rank in: the first is the one shown where two marks meet. A role that is none of these is not
// drawn.
const (
	RoleError      = "error"
	RoleBreakpoint = "breakpoint"
	RoleWarning    = "warning"
	RoleInfo       = "info"
	RoleHint       = "hint"
	RoleRemoved    = "removed"
	RoleChanged    = "changed"
	RoleAdded      = "added"
)

// GutterMark is a sign beside a line: Sign, of two cells at most, in the sign column of a program that
// shows one (Product.SignColumn).
type GutterMark struct {
	Line       int
	Sign, Role string
}

// RangeMark is a stretch of the text, [From, To). An empty one marks the letter at From, or the line's end.
type RangeMark struct {
	From, To Pos
	Role     string
}

// InlineMark is text after a line's end, which is no part of the buffer's text.
type InlineMark struct {
	Line       int
	Text, Role string
}

// Marks are one owner's marks on one buffer. Until they are set again they move with the text's edits, and
// one whose text is removed is gone.
type Marks struct {
	Gutter []GutterMark
	Ranges []RangeMark
	Inline []InlineMark
}
