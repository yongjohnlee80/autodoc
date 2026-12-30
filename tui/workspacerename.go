package tui

import "github.com/yongjohnlee80/autodoc/tui/feature"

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
	if h.wsNames == nil {
		h.wsNames = map[string]string{}
	}
	h.wsNames[from] = to
	delete(h.wsNames, to) // it is a workspace's name again
	shown := false
	for _, b := range h.buffers {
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

// wsNow is the name the workspace once called name has now: name itself while one is listed by it,
// or when none was renamed from it.
func (h *Host) wsNow(name string) string {
	for range len(h.wsNames) + 1 {
		to, renamed := h.wsNames[name]
		if !renamed || h.rootOf(name) != "" {
			return name
		}
		name = to
	}
	return name
}
