package tui

import (
	"maps"
	"slices"

	"github.com/yongjohnlee80/autodoc/core/kind"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE BUFFERS' WATCHERS (feature.BufferWatcher) are told from one place, tellBuffers, which compares
// each open buffer with what they were last told of it. So what called it does not matter: a path
// that calls no hook only has its event told at the next, and none can come out of order. The hooks
// are syncBuffers, which every path that opens, drops, names or reloads a buffer ends in; each
// edit's own pause (pauseFor); a landed write; and a read of a buffer's text (Core.BufferText).

// published is what the watchers were last told of a buffer.
type published struct {
	as      feature.Buffer // its file and kind
	open    bool           // it was a file's, not a draft
	version uint64         // its editor.Buffer.Changes
}

// savedAs is a write of a buffer that landed and is still to be told: the file written, its text, and
// the buffer's load (openedFile.gen) that makes it that file. It waits until the watchers know the
// buffer as that file, which a draft's first save may be told only by the load after it. A buffer that
// became anything else, by another load or a close, was never that file, and nothing is told.
type savedAs struct {
	ref  feature.FileRef
	uid  string // whose file: its workspace may be renamed before it is told
	text string
	gen  uint64
}

// bufferAs is b as a feature names it now. A file whose place on disk cannot be looked up now, its
// workspace's row gone or under a name the buffer does not have yet, is where it was: what became of
// the workspace is told once the buffer itself has followed.
func (h *Host) bufferAs(b *openBuffer) feature.Buffer {
	as := feature.Buffer{N: b.n, Kind: h.kindOf(&b.file)}
	if b.file.open {
		if b.file.ws != "" {
			as.Ref = feature.FileRef{WS: b.file.ws, Path: b.file.path}
		}
		as.Abs = h.pathOnDisk(b.file.ws, b.file.path)
		if p := h.published[b.n]; as.Abs == "" && p.open && p.as.Ref == as.Ref {
			as.Abs = p.as.Abs
		}
	}
	return as
}

// kindOf is how f's text is read: a derived document's as Markdown, a file opened raw (an HTML file's
// own bytes) as plain text, the rest by the daemon's registrations, a draft by its hint (Markdown
// with none).
func (h *Host) kindOf(f *openedFile) kind.Kind {
	switch {
	case !f.open:
		return h.resolver().Of(f.hint) // "" is Markdown
	case f.derived != "":
		return kind.Markdown
	case f.raw:
		return kind.Text
	}
	return h.resolver().Of(f.path)
}

// renamed is whether a buffer is another file or kind now than the watchers were told in p. A file
// whose path was not known then, its workspace not listed yet, is the file it was. open tells a
// draft from a file outside every workspace, which has no Ref either.
func renamed(p published, now feature.Buffer, open bool) bool {
	if p.open && open && p.as.Abs == "" && p.as.Ref == now.Ref && p.as.Kind == now.Kind {
		return false
	}
	return p.as != now || p.open != open
}

// tells is whether there is a watcher to tell, and the program runs (attach).
func (h *Host) tells() bool { return h.tellsBuffers && len(h.reg.BufferWatchers()) > 0 }

// tellBuffers tells the watchers what differs from what they were told. A buffer in its typing pause
// waits for that pause, but for flush, whose change is told now. Reached from inside a watcher, it
// runs once more when all have heard, never inside.
func (h *Host) tellBuffers(flush *openBuffer) {
	if !h.tells() {
		return // no text is read, and nothing kept, for no one
	}
	watchers := h.reg.BufferWatchers()
	if h.telling {
		h.tellAgain = true
		return
	}
	h.telling = true
	defer func() { h.telling = false }()
	for again := true; again; again = h.tellAgain {
		h.tellAgain = false
		h.tellOnce(watchers, flush)
		flush = nil
	}
}

func (h *Host) tellOnce(watchers []feature.BufferWatcher, flush *openBuffer) {
	if h.published == nil {
		h.published = map[int]published{}
	}
	tell := func(what func(feature.BufferWatcher)) {
		for _, w := range watchers {
			what(w)
		}
	}
	open := slices.Clone(h.buffers) // a watcher may open or close one: the next run tells of it
	for _, n := range slices.Sorted(maps.Keys(h.published)) {
		if !slices.ContainsFunc(open, func(b *openBuffer) bool { return b.n == n }) {
			as := h.published[n].as
			delete(h.published, n)
			tell(func(w feature.BufferWatcher) { w.BufferClosed(as) })
		}
	}
	for _, b := range open {
		if !slices.Contains(h.buffers, b) {
			continue // closed by a watcher since this run began: the next run says so
		}
		now, at := h.bufferAs(b), b.buf.Changes()
		p, known := h.published[b.n]
		if told := (published{as: now, open: b.file.open, version: at}); !known || renamed(p, now, b.file.open) || p.version != at && (!b.waiting || b == flush) {
			// kept first: a watcher that reads the buffer (BufferText) finds it told
			b.waiting = false
			h.published[b.n] = told
			text := []byte(b.buf.Value())
			h.reading.heard(b, text, at)
			switch {
			case !known:
				tell(func(w feature.BufferWatcher) { w.BufferOpened(now, text, at) })
			case renamed(p, now, b.file.open): // it carries the text: no Changed follows
				tell(func(w feature.BufferWatcher) { w.BufferRenamed(now, p.as, text, at) })
			default:
				tell(func(w feature.BufferWatcher) { w.BufferChanged(now, text, at) })
			}
		} else {
			if p.as != now { // its path is known now
				p.as = now
				h.published[b.n] = p
			}
			if b == flush {
				h.reading.heard(b, []byte(b.buf.Value()), at) // told before, and not changed since
			}
		}
		if s := b.saved; s != nil && b.file.open && h.published[b.n].version == at { // a change still waiting is told first
			b.saved = nil
			// closed by a watcher as it heard the above, b is in another load (dropBuffer), and its Closed is
			// all that is left to tell
			if s.gen == b.file.gen && s.ref == (feature.FileRef{WS: b.file.ws, Path: b.file.path}) {
				tell(func(w feature.BufferWatcher) { w.BufferSaved(now, []byte(s.text)) })
			}
		}
	}
}

// pauseFor is an edit of b: the watchers hear of it editPause after the last one.
func (h *Host) pauseFor(b *openBuffer) {
	if len(h.reg.BufferWatchers()) == 0 {
		return
	}
	b.waiting = true
	b.tellGen++
	gen := b.tellGen
	h.after(editPause, func() {
		if gen == b.tellGen && b.waiting {
			h.tellBuffers(b)
		}
	})
}

// wrote is a write of b that landed: text, to the file at. It is told once the watchers know b as that
// file, in the load b is in now.
func (h *Host) wrote(b *openBuffer, at feature.FileRef, text string) {
	b.saved = &savedAs{ref: at, uid: h.uidOf(at.WS), text: text, gen: b.file.gen}
}

// savedBy has the save of b still to be told wait for the load b has just begun: the one that reads
// what was saved, or the same again after a rename.
func (b *openBuffer) savedBy() {
	if b.saved != nil {
		b.saved.gen = b.file.gen
	}
}

// bufferRead is a read of a buffer (Core.BufferText) while the watchers are told: the text they last
// heard of it, and its count.
type bufferRead struct {
	b       *openBuffer
	text    []byte
	version uint64
}

// heard keeps text as what the watchers hear of b, when b is what is read.
func (r *bufferRead) heard(b *openBuffer, text []byte, version uint64) {
	if r != nil && r.b == b {
		r.text, r.version = text, version
	}
}

// BufferText is buffer n's text and count of changes, a change still waiting told first; ok is false
// for a buffer that is gone, by a watcher that heard of that change too. An edit a watcher makes as it
// hears is not in it: it is the text all have heard, and that edit is told after its own pause. From
// inside a watcher nothing is told: it is the text as it is, the others may not have heard of it yet,
// and a change still in its pause is told after that pause.
func (c core) BufferText(n int) (text []byte, version uint64, ok bool) {
	b := c.h.bufferNumbered(n)
	if b == nil || b.buf == nil {
		return nil, 0, false
	}
	if c.h.telling || !c.h.tells() {
		return []byte(b.buf.Value()), b.buf.Changes(), true
	}
	r := &bufferRead{b: b}
	c.h.reading = r
	c.h.tellBuffers(b)
	c.h.reading = nil
	if !slices.Contains(c.h.buffers, b) {
		return nil, 0, false
	}
	return slices.Clone(r.text), r.version, true // the watchers have r.text
}
