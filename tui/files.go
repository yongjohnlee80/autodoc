package tui

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	tuicore "github.com/yongjohnlee80/golib/tui"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
	"github.com/yongjohnlee80/golib/vfs"

	"github.com/yongjohnlee80/autodoc/core/kind"
	"github.com/yongjohnlee80/autodoc/internal/localfs"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui/explorer"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE NOTE IN THE EDITOR — opening, saving, and what is asked on the way.
//
// UNSAVED WORK IS NEVER LOST QUIETLY. Opening another file, switching workspace, reloading or
// quitting over unsaved edits asks first (save, discard, or stay), with Save focused. A save is
// written only over the version the file was read at (doc.write's condition), so a file that
// changed on disk since is never overwritten without asking: the conflict dialog offers keep,
// reload or overwrite.
//
// A load is off the loop, and applied only if it is still the latest open under the same workspace
// and connection: a slow load cannot replace a later one.
//
// A DERIVED DOCUMENT IS READ, NEVER WRITTEN. A PDF or a DOCX the daemon's build derives opens as
// its derived text in a read-only editor, badged with its kind ("[PDF · read-only]"): motions,
// find, copy and the outline work, edits and saves do not. File › Open with Default App opens the
// original with the desktop's default app.
//
// A FILE OUTSIDE EVERY WORKSPACE (docs/decisions/editor.md#files-outside-every-workspace) is opened
// by File › Open file… (SPC f) or made by File › New file… (SPC n): its workspace is "" and its
// path absolute, and the daemon reads and writes it with file.read and file.write, versions and
// conflicts as a workspace file's. A file inside a workspace's root opens as that workspace's
// (file.locate). An outside file stays open when the workspace changes, and has no search, links,
// backlinks or frontmatter check: the status line badges it.
//
// THE PAGE IS ALWAYS WRITABLE. With no file open, what is typed is an untitled draft: unsaved work
// like a file's, guarded the same way; saving it asks for its path in the new-file picker, creates
// the file with the draft's text, and opens it there, the cursor where it was.

type openedFile struct {
	ws      string // the workspace the file is in; "" for one outside every workspace, path absolute
	wsUID   string // who that workspace is, whatever its name (workspacerename.go); "" until it is listed
	path    string
	version string // the version the editor's text was read or written at
	open    bool
	dirty   bool
	gen     uint64 // numbers the opens; the latest wins
	// derived is the kind of a derived document ("PDF"), open read-only; "" for a file of text
	derived string
	// raw is an HTML file opened Raw (docs/decisions/editor.md#html-files-open-raw-or-simplified):
	// its own bytes, editable, read and written through the *_raw verbs; false for one opened
	// Simplified, as its derived text
	raw bool
	// hint is the draft's suggested name (buffer.new's "public.users.sql"): what it is called, and
	// read as, until a save names it. Not a path: nothing is written under it. "" for none
	hint string
	// then is what the unsaved question guards: run after save or discard, dropped by stay.
	then func()
	// thenAuth is who the unsaved question's Save writes as, and saveAuth who the conflict's
	// Overwrite does: the invocation that raised the question, whose step the answer continues
	// (docs/decisions/contract.md#who-an-invocation-acts-for), never the user's by default
	thenAuth, saveAuth authority
	// disk is how the file stands on disk, as its last check found it (diskwatch.go): diskVersion
	// the newer version a change found, diskAsked the one the user was last asked about
	disk                   diskState
	diskVersion, diskAsked string
	// taskGone is a todo task's file gone from its path for good, its task removed or open in
	// another buffer (todomove.go): its save is refused, never a second file of the task
	taskGone bool
	// crlf is a file that uses CRLF line breaks, as it was read (lineendings.go): it is written back
	// with them. false, the default, writes LF.
	crlf bool
	// base is the text the buffer last agreed with on disk, at version, as the editor holds it (LF):
	// read, written, or reloaded. Compare merges with it as the common ancestor (compare.go). baseOK
	// is false where the version moved without the text being held (a draft named, a file gone), or
	// the text is over compareBaseMax: Compare then merges the two sides alone.
	base   string
	baseOK bool
}

// compareBaseMax is the largest text kept as a buffer's base: past it, Compare merges two-way.
const compareBaseMax = 4 << 20

// setAgreed records that the buffer agrees with the disk at version, whose text is text (as the
// editor holds it): the one writer of the version and its base together, so a later Compare never
// merges against a base of another version.
func (n *openedFile) setAgreed(version, text string) {
	n.version = version
	if len(text) > compareBaseMax {
		n.dropBase()
		return
	}
	n.base, n.baseOK = text, true
}

// dropBase forgets the base: the version moved, or will, without its text held.
func (n *openedFile) dropBase() { n.base, n.baseOK = "", false }

// untitled is the draft's name wherever a file's path would show (the kit's, feature.Untitled).
const untitled = feature.Untitled

// name is the file's path; for the draft, its hint, or untitled.
func (n openedFile) name() string {
	switch {
	case n.open:
		return n.path
	case n.hint != "":
		return n.hint
	}
	return untitled
}

// readAs is the name the page's kind and syntax are read from: the file's path, or the draft's
// hint; "" for a draft with none, which is Markdown.
func (n openedFile) readAs() string {
	if n.open {
		return n.path
	}
	return n.hint
}

// outside reports whether the open file is outside every workspace.
func (n openedFile) outside() bool { return n.open && n.ws == "" }

// fileTitle is the file n's name as the page and the status line show it, a project's own by its path in the
// project, its badges in the language of the UI: a derived document's carries its read-only badge, an outside
// file's that it is in no workspace, which a project's own needs not (productproject.go).
func (h *Host) fileTitle(n openedFile) string {
	name, tr, own := n.name(), h.tr, n.open && h.inProject(n.path)
	if own {
		name = h.pathShown(n.path)
	}
	trf := func(id, arg string) string { return feature.Fill(tr(id), arg) }
	badges := []string{}
	if n.outside() && !own {
		badges = append(badges, tr("autodoc.text.files.no_workspace"))
	}
	if n.open && n.derived != "" {
		badges = append(badges, trf("autodoc.text.files.read_only", n.derived))
	}
	switch {
	case n.open && n.disk == diskChanged:
		badges = append(badges, tr("autodoc.text.files.changed_on_disk"))
	case n.open && n.disk == diskDeleted:
		badges = append(badges, tr("autodoc.text.files.deleted_on_disk"))
	}
	if len(badges) == 0 {
		return name
	}
	return name + "  [" + strings.Join(badges, " · ") + "]"
}

// outsideBadge marks a file outside every workspace (the kit's, feature.OutsideBadge).
const outsideBadge = feature.OutsideBadge

// readFile is doc.read of p in the workspace of names, or file.read of the absolute p when ws is "".
// raw reads an HTML file's own bytes (doc.read_raw, file.read_raw) where the plain verbs give its
// derived text.
func (h *Host) readFile(ctx context.Context, of wsHold, p string, raw bool) (any, error) {
	suffix := ""
	if raw {
		suffix = "_raw"
	}
	if of.ws == "" {
		res, err := h.call(ctx, "file.read"+suffix, p)
		return res, localOnly(err)
	}
	return h.call(ctx, "doc.read"+suffix, of.params(p)...)
}

// writeFile is doc.write of p in workspace ws, or file.write of the absolute p when ws is "".
// raw writes an HTML file's own bytes (doc.write_raw, file.write_raw), which the plain verbs refuse.
func (h *Host) writeFile(ctx context.Context, of wsHold, p string, content []byte, want string, raw bool) (any, error) {
	suffix := ""
	if raw {
		suffix = "_raw"
	}
	if of.ws == "" {
		res, err := h.call(ctx, "file.write"+suffix, p, content, want)
		return res, localOnly(err)
	}
	return h.call(ctx, "doc.write"+suffix, of.params(p, content, want)...)
}

// readOutside and writeOutside are readFile and writeFile of a file by its absolute path, in no workspace.
func (h *Host) readOutside(ctx context.Context, abs string) (any, error) {
	return h.readFile(ctx, wsHold{}, abs, false)
}

func (h *Host) writeOutside(ctx context.Context, abs string, content []byte, want string) (any, error) {
	return h.writeFile(ctx, wsHold{}, abs, content, want, false)
}

// params are a document verb's: the workspace by the name it had, rest, and who it is meant to be, when it
// has a UID.
func (w wsHold) params(rest ...any) []any {
	out := append([]any{w.ws}, rest...)
	if w.uid != "" {
		out = append(out, w.uid)
	}
	return out
}

// guard runs then, asking first when b has unsaved changes. b is shown first, so the user sees what
// the question is about, and the answer's Save writes the shown editor's text.
// unsavedAsk is the question guard asks about a buffer with unsaved changes, by its name: a whole
// sentence each action, so every language says it as its own (askBefore).
type unsavedAsk func(name string) string

// askBefore is the unsaved-changes question before action, one of close, reopen, reload,
// close_gone_from_the_workspace, close_gone_from_disk, quit and delete_workspace.
func (h *Host) askBefore(action string, args ...any) unsavedAsk {
	return func(name string) string {
		return h.trf("autodoc.text.files.unsaved_"+action, append([]any{name}, args...)...)
	}
}

func (h *Host) guard(b *openBuffer, ask unsavedAsk, then func()) {
	if !b.file.dirty {
		then()
		return
	}
	h.activate(b)
	b.file.then, b.file.thenAuth = then, h.authorityNow()
	h.set("App.unsavedQuestion", ask(b.file.name()))
	h.open("unsavedFile")
}

// unsaved answers the unsaved question.
func (h *Host) unsaved(answer string) {
	then, who := h.file.then, h.file.thenAuth
	h.file.then, h.file.thenAuth = nil, authority{}
	h.closeDialog("unsavedFile")
	switch answer {
	case "save":
		if !h.file.open {
			h.nameDraft(then) // the draft has no path yet: name it, then go on
			return
		}
		h.writeAs(who, h.active, h.core.Value(), h.file.version, then)
	case "discard":
		own, ok := h.active.ownRecovery()
		h.settleRecovery(h.active, own, ok)
		h.setDirty(false)
		if then != nil {
			then()
		}
	default: // stay
		h.restoreSettled()
	}
}

// openPath opens a file of the workspace in use, asking first over unsaved changes.
func (h *Host) openPath(p string) { h.openRef(feature.FileRef{WS: h.ws, Path: p}, true, nil) }

// openIn opens file p of workspace ws, entering ws first when it is not the one in use; either
// way, unsaved changes are asked about first.
func (h *Host) openIn(ws, p string) { h.openRef(feature.FileRef{WS: ws, Path: p}, true, nil) }

// openRef opens ref, asking first over unsaved changes: in the workspace in use, outside every
// workspace (ws ""), or in another workspace, entering it. The document left behind goes on the
// history (SPC b b) when remember is set; going back does not set it. proceed, when not nil, runs
// once the open goes ahead — after the unsaved question's Save or Discard, never after its Stay.
func (h *Host) openRef(ref feature.FileRef, remember bool, proceed func()) {
	h.openRefTo(ref, remember, proceed, nil)
}

// openRefTo is openRef, the cursor landing as land says once the document is shown (navigation.go):
// land goes with this open and no other, so an open that doesn't go ahead drops it.
func (h *Host) openRefTo(ref feature.FileRef, remember bool, proceed func(), land *landing) {
	h.openRefWith(ref, remember, proceed, land, false)
}

// openRefWith is openRefTo; newBuffer opens ref in a buffer of its own even over an empty one shown
// (File › Open in a new buffer). Like land, it goes with this open, through the HTML question, and
// with nothing else: a question cancelled takes it away with the open.
func (h *Host) openRefWith(ref feature.FileRef, remember bool, proceed func(), land *landing, newBuffer bool) {
	// a file outside every workspace is named by its absolute path: a relative one with no
	// workspace (none in use yet, say) names no file, and is refused here with why, not sent to
	// the daemon as an outside file it refuses as a bad path
	if ref.WS == "" && !filepath.IsAbs(ref.Path) {
		msg := h.trf("autodoc.notice.session.text", h.trf("autodoc.notice.files.open", ref.Path),
			h.tr("autodoc.notice.files.no_workspace_is_in_use_so_a_relative_path_names"))
		h.notify(msg)
		h.say(msg)
		return
	}
	// a file a plugin opens (its manifest's [open],
	// docs/decisions/plugins.md#plugins-that-open-file-types) goes to that plugin's command, by its
	// absolute path, in place of being opened: an .ipynb becomes a lab file, which it opens
	if h.plugins != nil {
		if e, ok := h.plugins.opener(ref.Path); ok {
			if abs := h.pathOnDisk(ref.WS, ref.Path); abs != "" {
				h.plugins.runPluginCommandArgs(e.key(), e.m.Open.Command, []string{abs})
				return
			}
		}
	}
	// an HTML file asks how to open it before anything else: entering its workspace closes the
	// file open now, which Cancel must leave as it is
	if kind.RawText(ref.Path) && !(h.file.open && h.file.ws == ref.WS && h.file.path == ref.Path) {
		held := h.wsHeld(ref.WS)
		h.askHowToOpen(ref.Path, func(raw bool) {
			ws, ok := held.now()
			if !ok {
				h.openGone(ref.Path, ref.WS)
				return
			}
			ref.WS = ws
			h.openRefAs(ref, remember, proceed, &raw, land, newBuffer)
		})
		return
	}
	h.openRefAs(ref, remember, proceed, nil, land, newBuffer)
}

// openRefAs is openRef once an HTML file's way of opening is known: raw, or nil for a file that
// is no question (load asks for one that is).
func (h *Host) openRefAs(ref feature.FileRef, remember bool, proceed func(), raw *bool, land *landing, newBuffer bool) {
	ref.WS = h.wsNow(ref.WS) // a place noted before its workspace was renamed (workspacerename.go)
	open := func(prev *editor.JumpPos) {
		if raw != nil {
			h.loadAs(ref.WS, ref.Path, prev, *raw, land)
			return
		}
		h.loadTo(ref.WS, ref.Path, prev, land)
	}
	goAhead := func() {
		if proceed != nil {
			proceed()
		}
	}
	leaving := func() *editor.JumpPos {
		if !remember || !h.file.open {
			return nil
		}
		at := h.core.JumpHere() // the place left, with the cursor and the view, for Ctrl+O
		return &at
	}
	// nothing is asked: the buffer left keeps its unsaved edits (buffers.go)
	prev := leaving()
	goAhead()
	if ref.WS != "" && ref.WS != h.ws && h.product == nil { // in another program, to open a file is no choice of KB
		h.enter(ref.WS) // entering closes no buffer
	}
	if b := h.bufferOf(ref); b != nil {
		if prev != nil && prev.Doc != docKey(ref) {
			h.jumps.Push(*prev) // a jump: the place left
		}
		if raw != nil && *raw != b.file.raw {
			// an HTML file open one way, asked for the other: its one buffer is read again that way,
			// which replaces its text, so unsaved changes are asked about first. The new way is set
			// before it is shown, so its page is never switched on (or off) the old way first.
			held := h.wsHeld(ref.WS)
			h.guard(b, h.askBefore("reopen"), func() {
				ws, ok := held.now()
				if !ok {
					h.openGone(ref.Path, ref.WS)
					return
				}
				b.file.raw = *raw
				h.activate(b)
				h.loadInto(b, ws, ref.Path, nil, *raw, land)
			})
			return
		}
		h.activate(b)
		h.say(h.trf("autodoc.notice.files.opened", ref.Path))
		h.land(land, ref, h.core.Value()) // the document is open already: the open lands at once
		h.askDiskOnEnter(b)
		h.focusEditor()
		return
	}
	if newBuffer || h.file.open || h.file.dirty || h.core.Value() != "" {
		h.activate(h.newBuffer()) // the page shown is a file or a draft with text, or a new tab was asked for
	}
	open(prev)
}

// reload reads the file again from disk, asking first over unsaved changes.
func (h *Host) reload() {
	if !h.file.open {
		return
	}
	h.guard(h.active, h.askBefore("reload"), func() { h.load(h.file.ws, h.file.path, nil) })
}

// load reads p of workspace ws ("" for the absolute path of a file outside every workspace) into
// the editor; once it is shown, prev (when not nil, and another document) goes on the history.
// Reading the open file again yields to a save that lands while it is read: the page is then what
// the disk holds, and the read is older.
//
// An HTML file it is not reading again asks first how to open it
// (docs/decisions/editor.md#html-files-open-raw-or-simplified): Simplified, its derived text
// read-only as any derived document, or Raw, its own bytes, editable. Read again (a reload, a
// conflict's), it keeps the way it was opened.
func (h *Host) load(ws, p string, prev *editor.JumpPos) { h.loadTo(ws, p, prev, nil) }

// loadTo is load, the cursor landing as land says once the document is shown.
func (h *Host) loadTo(ws, p string, prev *editor.JumpPos, land *landing) {
	again := h.file.open && h.file.ws == ws && h.file.path == p
	if !again && kind.RawText(p) {
		held := h.wsHeld(ws)
		h.askHowToOpen(p, func(raw bool) {
			if now, ok := held.now(); ok {
				h.loadAs(now, p, prev, raw, land)
				return
			}
			h.openGone(p, ws)
		})
		return
	}
	h.loadAs(ws, p, prev, again && h.file.raw, land)
}

// htmlOpen is the open question: what opens the HTML file once it is answered.
type htmlOpen struct{ then func(raw bool) }

// openAsChoices are how a document with two views opens, as Preferences stores them: asked each
// time, or always one way. A document with two views is one whose source is itself text a person
// edits (kind.RawText: HTML today; other formats join as they gain a raw view).
var openAsChoices = []string{"prompt", "raw", "simplified"}

// openAsLabels are openAsChoices as the chooser shows them: raw is a document's source, to edit;
// simplified, its text, read-only.
var openAsLabels = []string{"ask each time", "raw", "simplified"}

// askHowToOpen asks how to open p, a document with two views (its source raw, or its text
// simplified), then runs then with the answer; Cancel runs nothing. Preferences may answer for
// the user: raw, or simplified, every time.
func (h *Host) askHowToOpen(p string, then func(raw bool)) {
	switch h.prefs.openAs { // Preferences: how a document with two views opens
	case "raw":
		then(true)
		return
	case "simplified":
		then(false)
		return
	}
	h.htmlAsk = &htmlOpen{then: then}
	h.set("App.htmlOpenQuestion", h.trf("autodoc.text.files.open_simplified_its_text_read_only_or_raw_its_ht", filepath.Base(p)))
	h.open("openHTML")
}

// openHTMLAs is the open question's answer: "simplified", "raw", or "cancel", which leaves the page
// as it was.
func (h *Host) openHTMLAs(how string) {
	h.closeDialog("openHTML")
	ask := h.htmlAsk
	h.htmlAsk = nil
	if ask == nil {
		return
	}
	switch how {
	case "simplified":
		ask.then(false)
	case "raw":
		ask.then(true)
	default: // cancel
		h.restoreSettled()
	}
}

// loadAs is load, raw or not, into the active buffer.
func (h *Host) loadAs(ws, p string, prev *editor.JumpPos, raw bool, land *landing) {
	h.loadInto(h.active, ws, p, prev, raw, land)
}

// loadInto reads p into b off the loop; the answer lands in b, active or not, under b's own ticket:
// a switch of buffer or workspace meanwhile does not drop it.
func (h *Host) loadInto(b *openBuffer, ws, p string, prev *editor.JumpPos, raw bool, land *landing) {
	tk := h.bufferTicket(b, true)
	sess, gen, held := h.session.Gen(), b.file.gen, h.wsHeld(ws)
	again, read := b.file.open && b.file.ws == ws && b.file.path == p, b.file.version
	type answer struct {
		content, version string
		err              error
	}
	h.say(h.trf("autodoc.notice.files.opening", p))
	do(h, func(ctx context.Context) answer {
		res, err := h.readFile(ctx, held, p, raw)
		if err != nil {
			return answer{err: err}
		}
		m := feature.AsMap(res)
		b, _ := m["content"].([]byte)
		return answer{content: string(b), version: feature.Str(m, "version")}
	}, func(a answer) {
		if !tk.Current() {
			// a later open of b, or b closed, says its own; a reconnect alone drops this one, which
			// the status line must say: it said "opening p…", and nothing else would
			if h.session.Gen() != sess && b.file.gen == gen && slices.Contains(h.buffers, b) {
				h.openLost(p, sess)
				h.dropUnloaded(b)
			}
			if h.seams.readDropped != nil {
				h.seams.readDropped(p)
			}
			return
		}
		if held.heed(a.err) || held.void() {
			held.again(func() {
				if !tk.Current() {
					return
				}
				if now, ok := held.now(); ok {
					saved := b.saved != nil && b.saved.gen == b.file.gen
					h.loadInto(b, now, p, prev, raw, land)
					if saved {
						b.savedBy()
					}
					return
				}
				h.openGone(p, ws)
				if !h.restoreOpenFailed(b, ws, p) {
					h.dropUnloaded(b)
				}
			})
			return
		}
		if again && b.file.version != read {
			h.say(h.trf("autodoc.notice.files.kept_as_it_was_saved_while_it_was_read", p))
			return
		}
		if a.err != nil {
			h.failed(h.trf("autodoc.notice.files.open", p), a.err)
			// the status line said "opening p…": it says the open failed now, or it would read as an
			// open still under way, the page left untitled with nothing to say why
			h.say(h.trf("autodoc.notice.session.text", h.trf("autodoc.notice.files.open", p), feature.WireMessage(a.err)))
			h.missedLanding(land, a.err)
			if h.restoreOpenFailed(b, ws, p) { // a kept copy's file gone: its text becomes a draft
				return
			}
			h.dropUnloaded(b)
			return
		}
		if prev != nil && prev.Doc != docKey(feature.FileRef{WS: ws, Path: p}) {
			h.jumps.Push(*prev) // a jump: the place left, once the new document is shown
		}
		f := h.layoutComing[b]
		back := f.Path == p && (f.WS == ws || f.UID != "" && f.UID == h.uidOf(ws)) // a session brings it back: nobody opened it now
		delete(h.layoutComing, b)
		h.show(b, ws, p, a.content, a.version, raw) // the recent files note it (recent.go: Shown)
		if b == h.active {
			h.land(land, feature.FileRef{WS: ws, Path: p}, a.content)
		}
		h.say(h.trf("autodoc.notice.files.opened", h.pathShown(p)))
		if ws == "" && !h.inProject(p) {
			h.notify(h.trf("autodoc.notice.files.it_is_in_no_workspace_no_search_links_backlinks", p))
		}
		if !back { // else the keyboard stays where it is: in an agent, say, whose panel the page would cover
			h.focusEditor()
		}
	})
}

// openGone says on the status line that the open of p ended with its workspace, once called ws.
func (h *Host) openGone(p, ws string) {
	why := h.trf("autodoc.notice.events.workspace_was_removed", ws, h.tr("autodoc.notice.events.by_another_client"))
	h.say(h.trf("autodoc.notice.session.text", h.trf("autodoc.notice.files.open", p), why))
}

// dropUnloaded drops b when it was made for a file that never loaded: empty, unsaved, and not the
// only buffer. The page goes back to the one before it.
func (h *Host) dropUnloaded(b *openBuffer) {
	delete(h.layoutComing, b) // a session's layout waits for it no more, also when it is the only one
	if !b.file.open && !b.file.dirty && b.buf != nil && b.buf.Value() == "" && len(h.buffers) > 1 {
		h.dropBuffer(b)
	}
}

// openLost says on the status line that the open of p, asked under connection generation sess,
// was dropped by a stale answer: a reconnect since, or else another workspace entered meanwhile.
func (h *Host) openLost(p string, sess uint64) {
	why := h.tr("autodoc.notice.files.another_workspace_was_entered_meanwhile_open_it")
	if h.session.Gen() != sess {
		why = h.tr("autodoc.notice.files.the_connection_to_the_backend_was_renewed_meanwh")
	}
	h.say(h.trf("autodoc.notice.session.text", h.trf("autodoc.notice.files.open", p), why))
}

// show puts a file's text in buffer b, clean: p of workspace ws, or outside every one (""). b shown,
// the page follows it; not shown, only the buffer changes, and the page is set up when it is.
func (h *Host) show(b *openBuffer, ws, p, content, version string, raw bool) {
	h.adopt(b, ws, p, version, raw, &content)
}

// adopt makes b the buffer of p, at version: with content, its text, clean (show); with nil, b keeps
// its own text, unsaved (a draft written under p while it was edited further, or a task's file
// moved), and its base only if version is the one it had. Whether p is a
// derived document, and so read-only, is set here for any buffer: a headless editor's edits are
// refused as the widget's are (editorFor).
func (h *Host) adopt(b *openBuffer, ws, p, version string, raw bool, content *string) {
	b.file.ws, b.file.wsUID, b.file.path, b.file.open, b.file.dirty = ws, h.uidOf(ws), p, true, content == nil
	if content != nil {
		b.file.crlf = usesCRLF(*content) // a draft written under p (nil) keeps its own
		b.file.setAgreed(version, asEditorText(*content))
	} else if version != b.file.version {
		// a draft written under p: the base goes with the version it was of, and the caller, which
		// knows what it wrote, sets the new one (setAgreed). At the same version (a task's file
		// moved), the base is still that version's text, and stays.
		b.file.version = version
		b.file.dropBase()
	}
	b.file.hint = "" // a draft named: its path is its name now
	b.file.raw = raw
	b.file.derived = derivedOf(p, raw)
	b.file.disk, b.file.diskVersion, b.file.diskAsked = diskSame, "", "" // read or written just now
	b.file.taskGone = false
	h.watchFile(b)
	b.buf.SetName(docKey(feature.FileRef{WS: ws, Path: p}))
	if b != h.active {
		if s := h.splitOf(b); s != nil { // another split shows it: it is set up as the page is, in that split
			h.inSplit(s, func() { h.adoptOnPage(b, ws, p, raw, content) })
			return
		}
		ed := h.editorFor(b) // read-only now for a derived document
		if content != nil {
			ed.SetValue(*content) // a headless editor's: no widget, no textChanged
		}
		h.syncBuffers()
		h.emitOpenFor(b)
		h.applyPendingRestore(b, ws, p)
		return
	}
	h.adoptOnPage(b, ws, p, raw, content)
}

// adoptOnPage is adopt's rest for the page's buffer: its text, and the page that shows it.
func (h *Host) adoptOnPage(b *openBuffer, ws, p string, raw bool, content *string) {
	h.documentFor(ws, p, raw) // before the text: a page shown for the last file must not get this one's
	if content != nil {
		h.endMarkdownView()
		h.editor.SetValue(*content) // reports no textChanged: only typing does
	}
	h.syncPageWidth()
	h.page = h.takePage() // readPage's consumers read it
	h.readPage()
	h.showPage() // the relations are read for it (relations.go: Shown)
	h.htmlPaneNoteChanged()
	h.syncBuffers()
	// a script hears the file once it is in (luaevents.go); before a restored copy, which is an edit
	// of it: readPage again (registrations arriving) is no new page
	h.emitOpenFor(b)
	h.applyPendingRestore(b, ws, p)
}

// derivedOf is the kind of a derived document p is ("PDF"), read-only; "" for a file of text, and
// for one opened raw, its own bytes.
func derivedOf(p string, raw bool) string {
	if p != "" && kind.Of(p, nil) == kind.Derived && !raw {
		return kind.Label(p)
	}
	return ""
}

// readPage decides how the open page reads its file, the one place that does: on every open, and
// again whenever the daemon's registrations arrive, which a read may have beaten.
//
//   - A derived format's file is a derived document, read-only and badged, whatever the registrations
//     say or whether they have come: no build reads one but by its deriver, and none writes one.
//
//   - Its highlighting, outline and frontmatter check follow the daemon's kinds as last known: a
//     registered file's change from Markdown to plain text when they come.
//
//   - Its Rendered view, where the editor has one, only for a file read as Markdown.
//
// Unsaved text stays as it is: only how it is read changes.
func (h *Host) readPage() {
	h.file.derived = derivedOf(h.file.path, h.file.raw)
	h.core.SetReadOnly(h.file.derived != "")
	p := h.file.readAs()    // a draft's hint reads as a file's name would
	k := h.resolver().Of(p) // the daemon's registrations: it is the one indexing
	// Tab walks a Markdown table's cells (a draft with no hint is Markdown too)
	h.core.SetTableEditing(k == kind.Markdown || p == "")
	// a raw HTML file's Rendered view is its page: the GUI's own (documentFor), a terminal's the
	// note page's (notepage.go); a CSV or TSV file's is its table, in either editor
	h.setRendered(h.hasRendered())
	switch {
	case h.file.raw:
		h.set(h.split.source("syntaxDefinition"), "Plain text")
		h.setDirty(h.file.dirty)
		h.validateSoon(validateDelay)
		return
	}
	if h.file.derived == "" {
		if d, ok := h.p.SourceLanguages().DefinitionForFileName(p); ok && !d.DocumentAdapter {
			h.set(h.split.source("syntaxDefinition"), d.Name)
			h.setDirty(h.file.dirty)
			h.validateSoon(validateDelay)
			return
		}
	}
	h.set(h.split.source("syntaxDefinition"), syntaxOf.Of(k))
	h.setDirty(h.file.dirty) // the status line's title carries the badge
	h.validateSoon(validateDelay)
}

// hasRendered reports whether the open page has a Rendered view, by the file it is of (readPage).
func (h *Host) hasRendered() bool {
	p := h.file.readAs()
	return h.resolver().Of(p) == kind.Markdown || h.file.derived != "" || h.file.raw || tableComma(p) != 0
}

// endMarkdownView takes the Markdown view of what the page was before (a blank one's too) off the editor,
// when the file it is of now is not Markdown. Called before the file's text is set, or the whole of it is laid
// out as Markdown first, for nothing: a second for a source file of 3 MB. readPage and showPage set the rest.
func (h *Host) endMarkdownView() {
	if h.pageKind() == kind.Markdown && !h.file.raw {
		return
	}
	if !h.hasRendered() {
		h.setRendered(false)
	}
	if p := h.notePage(); p != nil {
		p.noRenderer()
	}
}

// syntaxOf is the editor's syntax for a kind, where no source language claims the file's name
// (kind.Table: a kind added is a kind given its syntax).
var syntaxOf = kind.NewTable(map[kind.Kind]string{
	kind.Markdown:   "Markdown",
	kind.Derived:    "Markdown",
	kind.YAML:       "YAML",
	kind.Text:       "Plain text",
	kind.Registered: "Plain text",
})

// resolver is how the host reads a path's kind: the daemon's registrations, as last known, and the
// workspace's text extensions.
func (h *Host) resolver() kind.Resolver {
	return kind.Resolver{Registrations: h.kinds, Text: h.textExtensions}
}

// setRendered gives the editor its Rendered view, or withholds it. The view draws Markdown, so
// only a page read as Markdown has one: a note, a derived document (its text is Markdown), or a
// draft whose hint is Markdown's or which has none. Code, YAML and plain text stay Raw, and the key
// that switches views does nothing there. Called at each change of document: load (through
// readPage) and closeFile, the two places that set the editor's text. Only an editor with a
// Rendered view answers (the GUI's).
func (h *Host) setRendered(on bool) {
	if h.renderedSet != nil {
		h.renderedSet(on)
		return
	}
	if rs, ok := h.editor.(renderedSwitch); ok {
		rs.SetRenderedEnabled(on)
	}
}

// redrawRendered lays the Rendered view out again: what it draws from beside the note changed, which
// no edit of the note's text says, as a lab note's cell outputs do when a plugin runs a cell
// (docs/decisions/plugins.md#lab-notes). Only an editor with a Rendered view answers (the GUI's);
// elsewhere it does nothing.
func (h *Host) redrawRendered() {
	if h.relaid != nil {
		h.relaid()
		return
	}
	if r, ok := h.editor.(relayouter); ok {
		r.Relayout()
	}
}

// recheckFile checks every open buffer's file against the disk on a new connection, which may have
// missed a change (recheckBuffer).
func (h *Host) recheckFile() {
	for _, b := range slices.Clone(h.buffers) {
		if b.file.open {
			h.recheckBuffer(b)
		}
	}
}

// recheckBuffer checks b's file against the disk: kept as it is at the version it was read at; read
// again, the cursor where it was, when it changed and has no unsaved changes (one that has finds
// out at its save, as a conflict); when it is gone, it follows its task if it was a todo task's
// (todomove.go), and is otherwise closed, after asking over unsaved changes, whose save writes it
// anew. A save that lands while it reads moves b's version on, and the read, older, is dropped.
func (h *Host) recheckBuffer(b *openBuffer) {
	tk, ws, p, read, raw := h.bufferTicket(b, false), b.file.ws, b.file.path, b.file.version, b.file.raw
	held := h.wsHeld(ws)
	abs := h.pathOnDisk(ws, p)
	hint := h.todoMoveOf(abs)
	// where it went, a sentence each, as every language says them
	gone, ask := "autodoc.notice.files.is_gone_from_the_workspace_closed", "close_gone_from_the_workspace"
	if ws == "" {
		gone, ask = "autodoc.notice.files.is_gone_from_disk_closed", "close_gone_from_disk"
	}
	type answer struct {
		content, version string
		fate             taskFate // gone: what became of its task
		err              error
	}
	do(h, func(ctx context.Context) answer {
		res, err := h.readFile(ctx, held, p, raw)
		if feature.Code(err) == rpc.CodeNotFound {
			return answer{err: err, fate: h.taskFateOf(ctx, held, p, abs, raw, hint)}
		}
		if err != nil {
			return answer{err: err}
		}
		m := feature.AsMap(res)
		c, _ := m["content"].([]byte)
		return answer{content: string(c), version: feature.Str(m, "version")}
	}, func(a answer) {
		if !tk.Current() || !b.file.open || b.file.version != read {
			return
		}
		if held.heed(a.err) || held.void() { // that it is not there under the old name says nothing
			held.again(func() {
				if tk.Current() && b.file.open {
					h.recheckBuffer(b)
				}
			})
			return
		}
		switch {
		case feature.Code(a.err) == rpc.CodeNotFound && b.file.taskGone:
			// settled already: its task is gone from this path for good
		case feature.Code(a.err) == rpc.CodeNotFound && h.followTask(b, a.fate):
		case feature.Code(a.err) == rpc.CodeNotFound, feature.Code(a.err) == golibrpc.CodeInvalidParams:
			if !b.file.dirty {
				h.dropBuffer(b)
				h.notify(h.trf(gone, p))
				return
			}
			b.file.version = "" // gone: a save writes it anew
			b.file.dropBase()
			h.guard(b, h.askBefore(ask), func() { h.dropBuffer(b) })
		case a.err != nil:
			h.failed(h.trf("autodoc.notice.files.check", p), a.err)
		case a.version == b.file.version:
		case b.file.dirty:
			h.notify(h.trf("autodoc.notice.files.changed_on_disk_while_the_backend_was_away_a_sav", p))
		default:
			row, col := h.editorFor(b).Line()
			h.show(b, ws, p, a.content, a.version, raw)
			h.editorFor(b).SetLine(row, col)
			h.notify(h.trf("autodoc.notice.files.read_again_it_changed_on_disk_while_the_backend", p))
		}
	})
}

// closeFile empties the active buffer: no file is open in it, and it is a new draft.
func (h *Host) closeFile() {
	h.unwatchFile(h.active)
	h.file.gen++
	h.documentFor("", "", false)
	h.editor.SetValue("")
	h.syncPageWidth()
	*h.file = openedFile{gen: h.file.gen}
	h.core.SetJumpDoc("")
	h.core.SetReadOnly(false)
	h.set(h.split.source("syntaxDefinition"), "Markdown")
	h.setRendered(true) // the draft is Markdown, whatever the file before it was
	h.set("App.statusCenter", "")
	h.clearDiagnostics()
	h.showPage()
	h.htmlPaneNoteChanged()
	h.syncBuffers()
	h.emitOpenFor(h.active) // the draft is the page now (luaevents.go)
}

// edited is the editor's text changing: typed, so the file (or the draft) has unsaved changes.
func (h *Host) edited() {
	h.pauseFor(h.active) // before syncBuffers, as in heardEdit
	if !h.file.dirty {   // [+] comes on: the buffer list's surfaces show it; a later edit changes none
		h.setDirty(true)
		h.syncBuffers()
	}
	h.pageVersion++ // an edit: the next page taken carries it (Page.Version)
	// a check or a feed the last pause scheduled is of text this keystroke changed: the next
	// pause schedules them again, from this keystroke
	h.split.fmGen++
	h.pageSoon()
	h.syncPageWidth()         // a line count with another number of digits widens the gutter
	h.compareSaw(h.active)    // an open Compare of the buffer hears the edit (compare.go)
	h.changeSoonFor(h.active) // a script's change handlers, after the pause (luaevents.go)
	h.followText(h.active)    // in another split too (splits.go)
}

func (h *Host) setDirty(v bool) {
	h.file.dirty = v
	mark := ""
	if v {
		mark = " [+]"
	}
	if h.file.open || v {
		h.set("App.statusCenter", h.fileTitle(*h.file)+mark)
	} else {
		h.set("App.statusCenter", "")
	}
}

// syncMode brings the status line's mode up to date with the editor's.
func (h *Host) syncMode() {
	h.setWhere(h.where)
	h.emitMode() // luaevents.go
}

// save writes the file at the version it was read at; the draft is named first.
func (h *Host) save() {
	if !h.file.open {
		h.nameDraft(nil)
		return
	}
	if h.file.derived != "" {
		h.notify(h.trf("autodoc.notice.files.is_read_only_its_text_is_derived_from_the_file_o", h.file.path, h.file.derived))
		return
	}
	h.write(h.active, h.core.Value(), h.file.version, nil)
}

// nameDraft opens the new-file picker to save the draft under a path; then runs once it is saved
// (a guarded open or switch), and is dropped when the picker is closed without one.
func (h *Host) nameDraft(then func()) {
	h.draft = &draftSave{then: then, b: h.active}
	says, paths := "autodoc.text.files.save_the_draft_a_path_in_the_workspace_md_is_add", h.files.Paths
	if h.product.project() != "" {
		says, paths = "autodoc.text.files.save_the_draft_in_the_project", nil // the workspace is the KB beside it
	}
	h.set("App.fileNameError", h.tr(says))
	h.setField("App.newFilePath", h.file.hint) // the name buffer.new suggested, to take or change
	h.newPick.SetAll(paths)
	h.newPick.Filter("")
	h.open("fileName")
}

// draftSave is a draft being named: what runs once it is saved, and the buffer it is.
type draftSave struct {
	then func()
	b    *openBuffer
}

// cursorBytes is the editor's cursor as a byte offset of its text, for the file the draft becomes.
func (h *Host) cursorBytes() int { return cursorBytesOf(h.core) }

// cursorBytesOf is an editor's cursor as a byte offset of its text.
func cursorBytesOf(ed *editor.EditorCore) int {
	row, col := ed.Line()
	lines := ed.Lines()
	at := 0
	for i := 0; i < row && i < len(lines); i++ {
		at += len(lines[i]) + 1
	}
	if row < len(lines) {
		n := 0
		for c := range tuicore.Graphemes(lines[row]) {
			if n == col {
				break
			}
			at += len(c)
			n++
		}
	}
	return at
}

// write writes content over the version want, then runs after. A stale version opens the conflict
// dialog. A write that landed before a follow-up failed (Committed) is read back: when the disk
// holds what was written, its version is adopted; otherwise someone wrote after it, which is a
// conflict. It is never sent again blindly. A file deleted on disk is created again, only if it is
// still gone (want ""). A disk check of b waits while the write is out, and runs once after
// (diskwatch.go): the TUI's own save is never an outside change.
func (h *Host) write(b *openBuffer, content, want string, after func()) {
	h.writeAs(h.authorityNow(), b, content, want, after)
}

// writeAs is write as who acts. A gated script's save (file.save, :w, a key or row's) is held to its
// workspace (docs/decisions/contract.md#path-commands-run-within-the-workspace): a document of the
// workspace it began in goes out as that workspace's doc.write, a file outside every workspace as
// file.write, each with its bounds, which the daemon holds the write to; a document of another
// workspace is refused here. A queued gated save whose workspace is no longer the current one is
// dropped, never re-aimed at the new one.
func (h *Host) writeAs(who authority, b *openBuffer, content, want string, after func()) {
	tk, ws, p, raw := h.bufferTicket(b, false), b.file.ws, b.file.path, b.file.raw
	sess, gen, held := h.session.Gen(), b.file.gen, h.wsHeld(ws)
	if err := who.check("save " + p); err != nil {
		h.failed(h.trf("autodoc.notice.files.save", p), err)
		return
	}
	switch {
	case who.gated() && who.ws != h.ws:
		h.notify(fmt.Sprintf("the workspace changed: %s's queued save of %s was dropped", who.script, p))
		return
	case who.gated() && ws != "" && ws != who.ws:
		h.notify(fmt.Sprintf("%s is outside the workspace: a script may not save it", p))
		return
	}
	if b.file.taskGone {
		// a todo task's file gone for good (todomove.go): written again, it would be a second file
		// of the task, or a removed one back
		h.notify(h.trf("autodoc.notice.todomove.save_refused", p))
		return
	}
	if b.file.disk == diskDeleted {
		want = "" // create only: refused if someone made it again meanwhile
	}
	b.saving = true
	b.saves++
	nth := b.saves
	if after == nil {
		after = b.saveThen
	}
	b.saveThen = nil
	settled := func() {
		b.saving = false
		if b.recheck {
			b.recheck = false
			h.diskSoon(b)
		}
	}
	type answer struct {
		version string
		err     error
		readErr error // the read-back after Committed
		same    bool  // the read-back holds what was written
	}
	h.say(h.trf("autodoc.notice.files.saving", p))
	// this save's own words on the status line: a later say, a later save's included, moves it on
	saidAt := h.saidSeq
	onDisk := withEndings(content, b.file.crlf) // the file's own line breaks, CRLF where it had them
	do(h, func(ctx context.Context) answer {
		ctx = withAuthority(ctx, who)
		res, err := h.writeFile(ctx, held, p, []byte(onDisk), want, raw)
		if err == nil {
			return answer{version: feature.Str(feature.AsMap(res), "version")}
		}
		if feature.Code(err) != rpc.CodeCommitted {
			return answer{err: err}
		}
		back, rerr := h.readFile(ctx, held, p, raw)
		if rerr != nil {
			return answer{err: err, readErr: rerr}
		}
		m := feature.AsMap(back)
		b, _ := m["content"].([]byte)
		return answer{err: err, version: feature.Str(m, "version"), same: string(b) == onDisk}
	}, func(a answer) {
		defer settled()
		// committed is the write known to have landed (Committed: read and compare, never send it
		// again); landed is that, with its version and content safe to take as what is on disk
		committed := a.err == nil || feature.Code(a.err) == rpc.CodeCommitted
		landed := a.err == nil || committed && a.readErr == nil && a.same
		if !tk.Current() {
			// a stale answer is not applied to b, which keeps its unsaved marker, but the status line,
			// which said "saving p…", says what became of the save, or it would seem under way for ever
			if slices.Contains(h.buffers, b) { // b closed: nothing left to say it of
				h.saveLost(p, committed, landed, a.readErr, h.session.Gen() != sess, b.file.gen != gen, h.saidSeq == saidAt)
			}
			return
		}
		if held.heed(a.err) {
			// refused before it was begun: the name had passed from its workspace. Written again, the same
			// text over the same version, once this one is settled and the name it has now is known.
			b.saveThen = after
			held.again(func() {
				h.p.Post(func() {
					if tk.Current() && b.saves == nth { // saved again while this one waited: that is the one to send
						h.writeAs(who, b, content, want, after)
					}
				})
			})
			return
		}
		if held.uid == "" && held.void() && (!committed || want == "") {
			// A workspace known by its name alone, and the name was not known to be its own as it was written:
			// refused under it, or by another that had it; and a file made anew may have been made in the
			// other's folder. Nothing is sent again: the text stays unsaved, and it is said.
			h.notify(h.trf("autodoc.notice.files.not_saved_its_workspace_changed", p))
			return
		}
		switch {
		case landed:
			// what was written is what is on disk at a.version: its text the base
			b.file.setAgreed(a.version, content)
			b.file.disk, b.file.diskVersion, b.file.diskAsked = diskSame, "", "" // what is on disk is what was written
			// typing during the save leaves the file unsaved: what is on disk is what was written
			newer := b.buf.Value() != content
			if !newer {
				b.buf.MarkSaved() // the command line's x reads it
				h.settleRecovery(b, recoveryKey{ws, p, ""}, true)
			}
			if b == h.active {
				h.setDirty(newer)
			} else {
				b.file.dirty = newer
			}
			h.wrote(b, feature.FileRef{WS: b.file.ws, Path: p}, content)
			h.syncBuffers()
			h.tellBuffers(b) // typed on since: that change, then the save
			h.notify(h.trf("autodoc.notice.files.saved", p))
			if !newer {
				h.reloadOnSave(b.file.ws, p) // the user's own script: loaded again at once
			}
			if !newer {
				h.emitLua("save", h.bufferInfo(b))
			}
			switch {
			case after == nil:
			case newer:
				// what the save guarded (a close, a quit) would drop the newer edit: ask again, over b
				h.activate(b)
				b.file.then, b.file.thenAuth = after, who
				h.set("App.unsavedQuestion", h.trf("autodoc.text.files.changed_again_while_it_was_saved_save_the_newer", p))
				h.open("unsavedFile")
			default:
				after()
			}
		case feature.Code(a.err) == rpc.CodeCommitted && a.readErr != nil:
			msg := h.trf("autodoc.notice.files.saved_but_it_could_not_be_read_back_reload_befor", p, feature.WireMessage(a.readErr))
			h.notify(msg)
			h.say(msg) // the status line said "saving p…"
		case feature.Code(a.err) == rpc.CodeConflict, feature.Code(a.err) == rpc.CodeCommitted:
			h.activate(b) // the conflict is b's: its answers act on the buffer shown
			b.file.saveAuth = who
			h.set("App.conflictQuestion", h.trf("autodoc.text.files.changed_on_disk_since_you_opened_it_compare", p))
			h.open("fileConflict")
		case feature.Code(a.err) == rpc.CodeNotFound:
			h.markDisk(b, diskDeleted, "") // the next save creates it again
			// the status line said "saving p…": it says the file is gone and the next save makes it
			h.say(h.trf("autodoc.notice.diskwatch.was_deleted_on_disk_its_text_is_kept_saving_crea", p))
		default:
			h.failed(h.trf("autodoc.notice.files.save", p), a.err)
			// the status line said "saving p…": it says the save failed now, as a failed open does, or
			// it would read as a save still under way, the reason only in a toast
			h.say(h.trf("autodoc.notice.session.text", h.trf("autodoc.notice.files.save", p), feature.WireMessage(a.err)))
		}
	})
}

// saveLost says what became of a save of p whose answer came stale. A write that landed is never
// told to be saved again (Committed is never sent twice): saved, when what was read back is what
// was written; else saved, but not read back (readErr) or differing on disk, and to reload before
// saving again. A write that did not land says why it was dropped, the connection renewed
// (renewed) or the buffer read again from disk (reread), and to save it again. A save that landed
// whole asks nothing of the user: it takes the status line only while that still holds its own
// "saving p…" (own: nothing said since, counted by say, not read from the text, which a later save
// of p says too), so a newer word there (the read again's "opened p", a later save's) stays; the
// notice says it either way.
func (h *Host) saveLost(p string, committed, landed bool, readErr error, renewed, reread, own bool) {
	var msg string
	switch {
	case landed:
		msg = h.trf("autodoc.notice.files.saved", p)
		if !own {
			h.notify(msg)
			return
		}
	case committed && readErr != nil:
		msg = h.trf("autodoc.notice.files.saved_but_it_could_not_be_read_back_reload_befor", p, feature.WireMessage(readErr))
	case committed:
		msg = h.trf("autodoc.notice.files.saved_but_the_disk_differs_from_what_was_written", p)
	default:
		why := h.tr("autodoc.notice.files.it_was_read_again_from_disk_meanwhile_save_it_ag")
		if renewed || !reread {
			why = h.tr("autodoc.notice.files.the_connection_to_the_backend_was_renewed_save_it")
		}
		msg = h.trf("autodoc.notice.session.text", h.trf("autodoc.notice.files.save", p), why)
	}
	h.say(msg)
	h.notify(msg)
}

// conflict answers the conflict dialog.
func (h *Host) conflict(answer string) {
	h.closeDialog("fileConflict")
	switch answer {
	case "reload":
		// the disk's version in place of the edits, as one undo step: u brings them back. The file
		// stays unsaved until it is in: a failed read keeps the edits guarded
		h.reloadShown()
	case "overwrite":
		h.overwrite()
	case "compare":
		// the disk's text and the buffer's merged, the buffer's edits kept where they conflict:
		// the result goes in the buffer, unsaved (compare.go)
		h.compare()
	default:
		h.notify(h.tr("autodoc.notice.files.kept_your_changes_the_disk_s_version_is_newer"))
	}
}

// reloadShown reads the shown buffer's file and puts it in the buffer as reloadFromDisk does,
// unsaved edits and all: the conflict dialog's Reload.
func (h *Host) reloadShown() {
	b := h.active
	tk, held := h.bufferTicket(b, false), h.wsHeld(b.file.ws)
	snap := diskSnap{of: held, path: b.file.path, raw: b.file.raw, version: b.file.version, saves: b.saves}
	do(h, func(ctx context.Context) diskRead { return readDisk(ctx, h, snap) }, func(r diskRead) {
		switch {
		case !tk.Current(), b.file.path != snap.path, b.file.ws != held.name():
		case b.saves != snap.saves, b.file.version != snap.version:
			h.diskSoon(b) // saved meanwhile: what was read may be older, and the save has settled the conflict or asked again
		case held.heed(r.err), held.void():
			held.again(func() {
				if tk.Current() && b == h.active {
					h.reloadShown()
				}
			})
		case r.missing:
			h.markDisk(b, diskDeleted, "")
		case r.err != nil:
			h.failed(h.trf("autodoc.notice.files.reload", snap.path), r.err)
		default:
			h.reloadFromDisk(b, r.content, r.version)
			h.notify(h.trf("autodoc.notice.files.reloaded_from_disk_u_brings_your_text_back", snap.path))
		}
	})
}

// overwrite writes the editor's text over whatever version is on disk now: it reads the version
// first, so the write is still conditional (a third writer in between is still a conflict).
func (h *Host) overwrite() {
	b := h.active
	who := b.file.saveAuth // the save the conflict stopped: Overwrite goes on as it acted
	b.file.saveAuth = authority{}
	tk, ws, p, raw := h.bufferTicket(b, false), b.file.ws, b.file.path, b.file.raw
	held := h.wsHeld(ws)
	type answer struct {
		version string
		gone    bool
		err     error
	}
	do(h, func(ctx context.Context) answer {
		res, err := h.readFile(withAuthority(ctx, who), held, p, raw)
		if feature.Code(err) == rpc.CodeNotFound {
			return answer{gone: true}
		}
		if err != nil {
			return answer{err: err}
		}
		return answer{version: feature.Str(feature.AsMap(res), "version")}
	}, func(a answer) {
		if !tk.Current() {
			return
		}
		if held.heed(a.err) || held.void() {
			held.again(func() {
				if tk.Current() && b == h.active {
					b.file.saveAuth = who
					h.overwrite()
				}
			})
			return
		}
		switch {
		case a.err != nil:
			h.failed(h.trf("autodoc.notice.files.overwrite", p), a.err)
		default:
			// gone: a create ("") writes it back
			h.writeAs(who, b, h.editorFor(b).Value(), a.version, nil)
		}
	})
}

// createFile creates a file at name (".md" added when it has no extension) and opens it, closing
// the picker (Enter in its path field is not its Create button): empty, or holding the draft when it
// is the draft being named. A path that exists, or is not a file, asks again with the reason.
func (h *Host) createFile(name string) {
	h.closeDialog("fileName")
	if strings.TrimSpace(strings.TrimPrefix(name, "/")) == "" {
		h.set("App.fileNameError", h.tr("autodoc.text.files.a_name_is_required"))
		h.open("fileName")
		return
	}
	ws, name, err := h.newFileAt(strings.TrimSpace(name))
	if err != nil {
		h.createRefused(name, err)
		return
	}
	ds := h.draft // the naming this create answers; a later nameDraft replaces h.draft; nil for New file
	if ds == nil {
		h.createEmpty(ws, name)
		return
	}
	b := ds.b
	content := h.editorFor(b).Value() // what is written: an edit after this is newer than the file
	own, owned := b.ownRecovery()     // the draft's copy, read before the draft becomes the file
	tk := h.bufferTicket(b, false)
	heldOf := h.wsHolder()
	root, raw := h.rootOf(ws), kind.RawText(name)
	do(h, func(ctx context.Context) created {
		return h.writeNew(ctx, heldOf, ws, name, root, []byte(content))
	}, func(a created) {
		if !tk.Current() {
			if a.err == nil {
				h.notify(h.trf("autodoc.notice.files.saved_the_draft_as", name)) // its buffer was closed meanwhile; the file is on disk
			}
			return
		}
		if a.err != nil {
			heldOf(ws).heed(a.err) // refused: the names are listed again before it is named again
			h.createRefused(name, a.err)
			return
		}
		held := heldOf(a.at.ws)
		now, there := held.now()
		if held.uid == "" && held.void() || !there {
			// whose folder it was written in is not known: the draft stays one, and is named again
			h.refuseName(name, h.tr("autodoc.notice.files.its_workspace_changed_as_it_was_written"))
			return
		}
		a.at.ws = now // it was written in the one that is meant, whatever its name by now
		if h.draft == ds {
			h.draft = nil // a newer draft's picker, opened while this write was in flight, stays
		}
		h.listFiles()
		h.loadWorkspaces() // the explorer lists it
		h.wrote(b, feature.FileRef{WS: a.at.ws, Path: a.at.path}, content)
		if b.buf.Value() != content {
			// edited while it was written (typing, a script, an agent): the buffer is the file now,
			// and keeps the newer text, unsaved, and the copies it came from; what the save guarded
			// (a close, a quit) would drop that text: ask again, over b
			h.adopt(b, a.at.ws, a.at.path, a.version, raw, nil)
			b.file.setAgreed(a.version, content) // what was written: a later Compare merges against it
			if ds.then == nil {
				h.notify(h.trf("autodoc.notice.files.saved_the_draft_as_it_changed_again_while_it_was", name))
				return
			}
			h.activate(b)
			b.file.then, b.file.thenAuth = ds.then, userAuthority() // the user named the draft
			h.set("App.unsavedQuestion", h.trf("autodoc.text.files.changed_again_while_it_was_saved_save_the_newer", name))
			h.open("unsavedFile")
			return
		}
		// the draft's text is on disk now: its copy, and the one it was restored from, go
		h.settleRecovery(b, own, owned)
		b.draft = ""
		land := &landing{at: cursorBytesOf(h.editorFor(b))} // the cursor where it was in the draft
		b.file.dirty = false                                // written: the load below finds it saved
		h.loadInto(b, a.at.ws, a.at.path, nil, raw, land)
		b.savedBy()
		if ds.then != nil {
			ds.then()
		}
	})
}

// newFileAt is where a new file called name goes: in the workspace in use, a Markdown file unless it says
// otherwise; or, in another program's project, in that folder and called just what was typed, whichever KB
// stands beside it. There an absolute path is one outside every workspace (ws "").
func (h *Host) newFileAt(name string) (ws, at string, err error) {
	if root := h.product.project(); root != "" {
		if filepath.IsAbs(name) {
			return "", filepath.Clean(name), nil
		}
		if err := inWorkspace(root, filepath.ToSlash(name)); err != nil {
			return "", name, errors.New(h.trf("autodoc.text.files.not_in_the_project", name))
		}
		return "", filepath.Join(root, filepath.FromSlash(name)), nil
	}
	name = strings.TrimSpace(strings.TrimPrefix(name, "/"))
	if path.Ext(name) == "" {
		name += ".md"
	}
	return h.ws, name, nil
}

// created is writeNew's answer: where the new file is (ws "" for outside every workspace, its
// path then absolute) and its version.
type created struct {
	at      located
	version string
	err     error
}

// writeNew writes content to a new file, never over one: name in workspace ws, whose folder on this
// machine's disk is root ("" until the workspace is listed), or with ws "" the absolute path name. A
// workspace's name must stay in it (inWorkspace) before anything is written. A path the daemon says
// a workspace indexes is that workspace's file (doc.write); any other text file, a .csv, .go or .sql
// the workspace does not index, is written beside it as a file outside every workspace
// (file.write), as File › New file writes one. An HTML file is written as its own bytes (raw), which
// the plain verbs refuse. Off the loop.
func (h *Host) writeNew(ctx context.Context, heldOf func(ws string) wsHold, ws, name, root string, content []byte) created {
	abs := name
	if ws != "" {
		if err := inWorkspace(root, name); err != nil {
			return created{err: err}
		}
		abs = ""
		if root != "" {
			abs = filepath.Join(root, filepath.FromSlash(name))
		}
	}
	at := located{ws: ws, path: name}
	if abs != "" {
		if at = h.locate(ctx, abs); at.err != nil {
			return created{err: at.err}
		}
		if at.ws == "" {
			at.path = abs
		}
	}
	raw := kind.RawText(name)
	res, err := h.writeFile(ctx, heldOf(at.ws), at.path, content, "", raw)
	if err == nil {
		return created{at: at, version: feature.Str(feature.AsMap(res), "version")}
	}
	if feature.Code(err) != rpc.CodeCommitted {
		return created{err: err}
	}
	// landed: its version for the next save, read back ("" if that fails: the next save conflicts)
	back, _ := h.readFile(ctx, heldOf(at.ws), at.path, raw)
	return created{at: at, version: feature.Str(feature.AsMap(back), "version")}
}

// inWorkspace refuses a workspace's name that is not a clean path in it (vfs.CheckMutable, as
// doc.write applies) or that leads out of its folder root through a link (localfs.Resolve, as
// file.locate compares a path with a root): file.write would write anywhere. root "" (the workspace
// not listed yet) leaves the write to doc.write, which checks its own root.
func inWorkspace(root, name string) error {
	out := fmt.Errorf("%s is not in this workspace: name a file under its folder, or use File › New file… for any path", name)
	if vfs.CheckMutable("create", name) != nil {
		return out
	}
	if root == "" {
		return nil
	}
	rel, err := filepath.Rel(localfs.Resolve(filepath.Clean(root)), localfs.Resolve(filepath.Join(root, filepath.FromSlash(name))))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return out
	}
	return nil
}

// createRefused says why name was not created (refuseName).
func (h *Host) createRefused(name string, err error) {
	reason := feature.WireMessage(err)
	if feature.Code(err) == rpc.CodeConflict {
		reason = h.trf("autodoc.notice.files.exists_pick_another_name_or_open_it", name)
	}
	h.refuseName(name, reason)
}

// refuseName says why name was not created, as a notification and under the name field, and asks
// again for a name.
func (h *Host) refuseName(name, reason string) {
	h.notify(h.trf("autodoc.notice.files.create", name, reason))
	h.set("App.fileNameError", reason)
	h.open("fileName")
}

// createEmpty is File › New file: an empty file at name, opened in a buffer of its own.
func (h *Host) createEmpty(ws, name string) {
	tk, sess, heldOf := h.ticket(nil, feature.TicketWorkspace), h.session.Gen(), h.wsHolder()
	root, raw := h.rootOf(ws), kind.RawText(name)
	do(h, func(ctx context.Context) created {
		return h.writeNew(ctx, heldOf, ws, name, root, []byte{})
	}, func(a created) {
		if !tk.Current() {
			if a.err == nil {
				h.openLost(name, sess) // created, but not opened: said, or it would seem not made
			}
			return
		}
		if a.err != nil {
			heldOf(ws).heed(a.err) // refused: the names are listed again before it is named again
			h.createRefused(name, a.err)
			return
		}
		held := heldOf(a.at.ws)
		held.again(func() {
			if now, ok := held.now(); ok {
				h.openRefAs(feature.FileRef{WS: now, Path: a.at.path}, true, nil, &raw, nil, false)
				return
			}
			h.openGone(name, a.at.ws)
		})
		h.listFiles()
		h.loadWorkspaces() // the explorer lists it
	})
}

// quit quits, asking first over unsaved changes: Save (then quit once it is written), Discard, or
// Stay. Every way out comes here: File › Exit, Ctrl+Q, SPC Q, the command line's q, the too-small
// screen's Quit and the GUI window's close button (WithQuit).
func (h *Host) quit() { h.guardAll(h.askBefore("quit"), h.quitSession) }

// listFiles reads every file of the workspace in use, in path order.
func (h *Host) listFiles() {
	tk, ws := h.ticket(&h.listSeq, feature.TicketWorkspace), h.ws
	if ws == "" { // none in use, as in a project with no KB: nothing to ask for, and nothing to try again
		h.listRetry = 0
		h.resetFiles()
		return
	}
	held := h.wsHeld(ws)
	do(h, func(ctx context.Context) feature.AnswerOf[[]string] {
		paths, err := explorer.ListAll(ctx, h.call, ws)
		return feature.Answered(paths, err)
	}, func(a feature.AnswerOf[[]string]) {
		if !tk.Current() {
			return
		}
		if a.Err() != nil {
			// a daemon still warming up can fail a listing; an empty list would stay empty until a
			// file changed, so try again, a little later each time, while nothing newer has asked
			held.heed(a.Err()) // no workspace by that name: it has another by now, and the names are listed
			if h.listRetry == 0 {
				h.failed("files", a.Err())
			}
			h.listRetry = min(max(2*h.listRetry, feature.ListRetryFirst), feature.ListRetryMax)
			h.after(h.listRetry, func() {
				if tk.Current() {
					h.listFiles()
				}
			})
			return
		}
		h.listRetry = 0
		h.setFiles(a.Value) // the recent files and the explorer are listed again by them (Listed)
	})
}
