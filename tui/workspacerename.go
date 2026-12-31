package tui

import (
	"slices"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// A WORKSPACE UNDER ANOTHER NAME. The daemon takes a workspace by its name and knows none it had
// before, while a buffer, the jump list and the recent files name each file by it. So a rename, this
// window's or another client's, is carried to all that is open; and a place noted under the old name
// is read as the new one when it is gone to.

// workspaceRenamed is workspace from being to now, its row listed and h.ws following already: each
// open file of it is that workspace's under the new name, its text, undo and unsaved edits as they
// were, and what follows the page shown (links, outline, checks) reads it anew.
func (h *Host) workspaceRenamed(from, to string) {
	if from == to || to == "" {
		return
	}
	h.wsRenames = append(h.wsRenames, wsRename{from, to})
	if h.wsNames == nil {
		h.wsNames = map[string]string{}
	}
	for was, now := range h.wsNames {
		if now == from { // renamed before: every name it had leads to the one it has, never through another
			h.wsNames[was] = to
		}
	}
	h.wsNames[from] = to
	delete(h.wsNames, to) // it is a workspace's name again
	shown := false
	for _, b := range h.buffers {
		if b.saved != nil && b.saved.ref.WS == from {
			b.saved.ref.WS = to
		}
		if !b.file.open || b.file.ws != from {
			continue
		}
		b.file.ws = to
		b.buf.SetName(docKey(feature.FileRef{WS: to, Path: b.file.path}))
		shown = shown || b == h.active
	}
	if shown {
		h.documentFor(h.file.ws, h.file.path, h.file.raw)
		h.showPage()
	}
	h.syncBuffers()
}

// wsNow is the name the workspace once called name has now: name itself while one is listed by it, or
// when none was renamed from it. It is for a place noted at no known time, a jump's or a recent file's.
func (h *Host) wsNow(name string) string {
	if to, renamed := h.wsNames[name]; renamed && h.rootOf(name) == "" {
		return to
	}
	return name
}

// wsRename is one rename this run heard of.
type wsRename struct{ from, to string }

// wsHold is what work that names a workspace and ends later, a request or a question, is held against.
type wsHold struct {
	h    *Host
	from int    // the renames heard of before it began
	ws   string // the workspace's name then
}

// wsHeld begins work that names the workspace ws.
func (h *Host) wsHeld(ws string) wsHold { return wsHold{h, len(h.wsRenames), ws} }

// now is the name that same workspace has by now, whoever has the old one.
func (w wsHold) now() string { return w.h.wsSince(w.from, w.ws) }

// renamed reports whether the workspace was renamed since, even if it has its old name back, or its name
// given to another. A request's answer is not to be used then: it was asked by a name that, when the
// daemon took it, may have been no workspace's, or another's.
func (w wsHold) renamed() bool {
	return slices.ContainsFunc(w.h.wsRenames[w.from:], func(r wsRename) bool { return r.from == w.ws || r.to == w.ws })
}

// wsSince is the name that the workspace called ws after the first from renames has now.
func (h *Host) wsSince(from int, ws string) string {
	for _, r := range h.wsRenames[from:] {
		if r.from == ws {
			ws = r.to
		}
	}
	return ws
}
