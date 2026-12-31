package tui

import (
	"slices"
	"strings"

	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// WHOSE FILES. A workspace's name can be changed, and given to another workspace once it is free. Its UID
// is its own for good. So what this window holds of a workspace is bound to the UID, and the name beside it
// is a label: each open file (openedFile.wsUID), the workspace in use (Host.wsUID), a request or a question
// under way (wsHold), and a place noted by a name (wsWas).
//
// Only a listing says who has which name (takeWorkspaces). The event log, and the answer to this window's own
// rename or removal, say that something changed, and have the workspaces listed again (but see renamedHere). So it does not matter in what order a rename, a removal and a listing are heard of, which
// workspace the window is in, or whether the connection was away as it happened.
//
// A document's request gives the UID beside the name (readFile, writeFile), and the daemon refuses it, with
// nothing done, when the name is another's by then. That is word of a name too (heed).

// uidOf is the UID of the workspace listed as name; "" when none is, or it has none.
func (h *Host) uidOf(name string) string {
	for _, w := range h.workspaces.All() {
		if w.name == name {
			return w.uid
		}
	}
	return ""
}

// nameOf is the name the workspace uid is listed by; false when it is not listed.
func nameOf(list []wsInfo, uid string) (string, bool) {
	i := slices.IndexFunc(list, func(w wsInfo) bool { return uid != "" && w.uid == uid })
	if i < 0 {
		return "", false
	}
	return list[i].name, true
}

// takeWorkspaces takes list as the workspaces there are, and settles by it all that is open. A file goes
// with its workspace: under another name it is that one's, its text, undo and unsaved edits as they were;
// with the workspace gone it closes, or is a draft when it has unsaved text (keepDrafts), and never the
// file of another that has the name now. A workspace listed and not ready is there. A workspace with no
// UID, which a daemon with no store serves, is known by its name alone.
func (h *Host) takeWorkspaces(list []wsInfo) {
	for _, was := range h.workspaces.All() {
		if now, ok := nameOf(list, was.uid); was.uid != "" && (!ok || now != was.name) {
			h.nameMoved(was.name, now) // now "" for one gone
			if h.wsWas == nil {
				h.wsWas = map[string]string{}
			}
			h.wsWas[was.name] = was.uid
		}
	}
	h.wsUnsettled, h.wsUnlisted = false, false
	var gone, moved []*openBuffer
	for _, b := range h.buffers {
		if s := b.saved; s != nil {
			if now, ok := nameOf(list, s.uid); ok {
				s.ref.WS = now // the save still to be told is of the same file
			}
		}
		if !b.file.open || b.file.outside() {
			continue
		}
		if b.file.wsUID == "" { // opened before its workspace was listed
			i := slices.IndexFunc(list, func(w wsInfo) bool { return w.name == b.file.ws })
			if i >= 0 {
				b.file.wsUID = list[i].uid
			}
			continue
		}
		if now, ok := nameOf(list, b.file.wsUID); !ok {
			gone = append(gone, b)
		} else if now != b.file.ws {
			moved = append(moved, b)
		}
	}
	h.keepDrafts(gone) // while their name still tells them from the others'
	for _, b := range moved {
		b.file.ws, _ = nameOf(list, b.file.wsUID)
		b.buf.SetName(docKey(feature.FileRef{WS: b.file.ws, Path: b.file.path}))
	}
	h.showWorkspaceRows(list)
	h.followSelection(list)
	if slices.Contains(moved, h.active) { // what follows the page (links, outline, checks) reads it anew
		h.documentFor(h.file.ws, h.file.path, h.file.raw)
		h.showPage()
	}
	if len(moved) > 0 {
		h.syncBuffers()
	}
	waits := h.wsWaits
	h.wsWaits = nil
	for _, again := range waits {
		again()
	}
}

// followSelection has the workspace in use follow its own, as the open files do. One that is gone is left
// for loadWorkspaces to enter another, one with the same name included.
func (h *Host) followSelection(list []wsInfo) {
	if h.ws == "" {
		return
	}
	if h.wsUID == "" {
		h.wsUID = h.uidOf(h.ws)
		return
	}
	now, ok := nameOf(list, h.wsUID)
	switch {
	case !ok:
		h.wsUID, h.entered = "", false
	case now != h.ws:
		was := h.ws
		h.ws = now // the same root and index under its new name: nothing to reopen
		h.showWhere(h.whereState)
		if h.remember != nil {
			h.remember(now) // the next start asks for it by this name
		}
		h.kbRenamed(was, now)
	}
}

// nameMoved is word that name is, or was for a time, not the workspace's that had it: what was asked by it
// before is void (wsHold), also when that workspace has it back by now.
func (h *Host) nameMoved(names ...string) { h.wsMoved = append(h.wsMoved, names...) }

// namesMayHaveMoved is the event log's word on names: a listing is on its way that says what they are now.
func (h *Host) namesMayHaveMoved(names ...string) {
	h.nameMoved(names...)
	h.wsUnsettled = true
}

// wsNames are the names in list, each with who has it: the same as long as nobody was named, renamed, added
// or removed.
func wsNames(list []wsInfo) string {
	var b strings.Builder
	for _, w := range list {
		b.WriteString(w.name + "\x00" + w.uid + "\n")
	}
	return b.String()
}

// wsNow is the name the workspace once called name has now: name itself while one is listed by it, or
// when none that had it is listed. It is for a place noted by its name alone, a jump's or a recent file's.
func (h *Host) wsNow(name string) string {
	if h.rootOf(name) == "" {
		if now, ok := nameOf(h.workspaces.All(), h.wsWas[name]); ok {
			return now
		}
	}
	return name
}

// wsHold is what work that names a workspace and ends later, a request or a question, is held against.
type wsHold struct {
	h       *Host
	from    int  // the names moved before it began
	unsure  bool // it began when it was not known what the names are
	ws, uid string
}

// wsHeld begins work that names the workspace ws.
func (h *Host) wsHeld(ws string) wsHold { return h.wsHolder()(ws) }

// wsHolder is wsHeld for work that finds out the workspace it names only as it runs: as wsHeld would have
// answered when the work began.
func (h *Host) wsHolder() func(ws string) wsHold {
	from, unsure, list := len(h.wsMoved), h.wsUnsettled, h.workspaces.All()
	return func(ws string) wsHold {
		w := wsHold{h: h, from: from, unsure: unsure, ws: ws}
		for _, l := range list {
			if l.name == ws {
				w.uid = l.uid
			}
		}
		return w
	}
}

// now is the name that same workspace has now, whoever has the old one; false when it is gone.
func (w wsHold) now() (string, bool) {
	if w.uid == "" {
		return w.ws, true // outside every workspace, or one known by its name alone
	}
	return nameOf(w.h.workspaces.All(), w.uid)
}

// name is now's name; "" for one that is gone, which no open file is of.
func (w wsHold) name() string {
	now, _ := w.now()
	return now
}

// void reports whether the name asked by was, as it began or at any time since, not known to be the
// workspace's. The answer is not to be used then: the daemon may have taken the name for no workspace's, or another's.
func (w wsHold) void() bool {
	return w.ws != "" && (w.unsure || slices.Contains(w.h.wsMoved[w.from:], w.ws))
}

// heed takes err, the answer to a document's request, for what it says of the name asked by, and reports
// whether the daemon refused it as no longer that workspace's: nothing was done then, and it may be asked
// again once the workspaces are listed (again), a write too. One refused time after time with its name as it
// was is a failure like any other.
func (w wsHold) heed(err error) bool {
	if w.uid == "" {
		return false
	}
	if feature.Code(err) != rpc.CodeNoSuchWorkspace {
		delete(w.h.wsRefused, w.uid)
		return false
	}
	if w.h.wsRefused == nil {
		w.h.wsRefused = map[string]int{}
	}
	if !w.void() { // of those out together as the name moved, one: the first to be heard makes the others void
		w.h.wsRefused[w.uid]++
	}
	if w.h.wsRefused[w.uid] > wsRefusals {
		delete(w.h.wsRefused, w.uid)
		return false
	}
	w.h.namesMayHaveMoved(w.ws)
	w.h.loadWorkspaces()
	return true
}

// wsRefusals is how many refusals in a row of one workspace's requests are taken for a name on the move.
const wsRefusals = 3

// again runs ask, a void request to be asked anew, once what the names are now is known.
func (w wsHold) again(ask func()) {
	if w.h.wsUnsettled {
		w.h.wsWaits = append(w.h.wsWaits, ask)
		return
	}
	ask()
}
