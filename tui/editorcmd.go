package tui

import (
	"errors"

	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
)

// THE COMMAND LINE — the editor's own ':' prompt (golib's VIM Commands), with AutoDoc's half:
//
//	w, wq, x   the editor's writeRequested(quit): writeFromEditor
//	q, q!      the editor's quitRequested(force): quitFromEditor
//
// and AutoDoc's own commands composed into the editor's from the command catalog (feature/catalog.go): its
// own (editorEntries), each feature's, and the Lua ones (script.go).

// writeFromEditor saves, as File › Save does, and quits once the file is written when quit (wq, x).
// An untitled draft asks for its path first; a quit then waits for it, and is dropped if the
// picker is closed.
func (h *Host) writeFromEditor(quit bool) {
	var then func()
	if quit {
		then = func() { h.guardAll(h.askBefore("quit"), h.quitSession) } // the other modified buffers are asked about
		if h.splitMany() {
			then = h.closeSplit
		}
	}
	switch {
	case !h.file.open:
		h.nameDraft(then)
	case h.file.derived != "":
		h.save() // says why it is read-only
	default:
		h.write(h.active, h.core.Value(), h.file.version, then)
	}
}

// quitFromEditor is q, asking over unsaved changes as every quit does, and q!, which discards the
// shown buffer's. The other modified buffers are asked about even then: q! is said of the one shown.
// Of several splits it closes the one it is said in, as Vim's does; its file stays open, its changes with it.
func (h *Host) quitFromEditor(force bool) {
	if h.splitMany() {
		h.closeSplit()
		return
	}
	if force {
		// discarded on purpose: nothing to keep, and a copy kept earlier goes too
		own, ok := h.active.ownRecovery()
		h.settleRecovery(h.active, own, ok)
		h.setDirty(false)
		h.guardAll(h.askBefore("quit"), h.quitSession)
		return
	}
	h.quit()
}

// openCommandLine is Ctrl+; and Search › Command line…: the editor's ':' prompt in every editor
// mode, so the Text mode's users reach the commands, their own Lua ones among them.
func (h *Host) openCommandLine() {
	h.keep(h.focusPage())
	h.keep(h.p.Call(h.split.id, "openCommandLine"))
}

// editorEntries are AutoDoc's verbs of the command line, as catalog entries (feature/catalog.go): find and
// nohl are the page's find (marked words, "finding …", n and N, as / is), so the prompt and / share
// one find, and replace golib's own.
func (h *Host) editorEntries() []feature.Entry {
	return []feature.Entry{
		{ID: "find.term", Title: "find a term in the page", Verb: "find", Args: "<term>",
			Help: "find term in the page; n and N go to the next and previous",
			Run: func(x feature.Invocation) error {
				if x.Line == "" {
					return errors.New("find: what? find <term>")
				}
				h.findInPage(x.Line)
				return nil
			}},
		{ID: "find.clear", Title: "clear the find", Verb: "nohl", Help: "clear the find", Run: func(feature.Invocation) error {
			h.core.SetFind("", editor.FindOptions{})
			h.clearFind()
			return nil
		}},
	}
}

// findInPage starts the page's find for pattern, as / then Enter does, and goes to the first match
// from the cursor. The editor's own active find (replace leaves one) is cleared so n and N are the
// page find's.
func (h *Host) findInPage(pattern string) {
	h.core.SetFind("", editor.FindOptions{})
	h.find.pending = findPage
	h.startFind(pattern)
}
