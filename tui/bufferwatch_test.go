package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/tui/feature"
	tuicore "github.com/yongjohnlee80/golib/tui"
)

// watcher is a feature that notes what it hears of the buffers. All of it is the loop's.
type watcher struct {
	heard []string
	at    map[int]uint64 // the version last told of each buffer
	fault string         // a version told that is less than one before it
	on    func(what string, b feature.Buffer)
}

func (*watcher) Name() string                         { return "test-buffers" }
func (*watcher) State() map[string]any                { return nil }
func (*watcher) Commands() map[string]feature.Command { return nil }

func fileNamed(b feature.Buffer) string {
	switch {
	case b.Ref != (feature.FileRef{}):
		return b.Ref.WS + ":" + b.Ref.Path
	case b.Abs != "":
		return filepath.Base(b.Abs)
	}
	return "draft"
}

func (w *watcher) hear(what string, b feature.Buffer, text []byte, v uint64) {
	if v < w.at[b.N] {
		w.fault = fmt.Sprintf("%s of %d at %d, told %d before", what, b.N, v, w.at[b.N])
	}
	w.at[b.N] = v
	w.heard = append(w.heard, fmt.Sprintf("%s %d %s %q", what, b.N, fileNamed(b), text))
	if w.on != nil {
		w.on(what, b)
	}
}

func (w *watcher) BufferOpened(b feature.Buffer, text []byte, v uint64) { w.hear("opened", b, text, v) }
func (w *watcher) BufferRenamed(b, was feature.Buffer, text []byte, v uint64) {
	w.hear("renamed from "+fileNamed(was)+",", b, text, v)
}
func (w *watcher) BufferChanged(b feature.Buffer, text []byte, v uint64) {
	w.hear("changed", b, text, v)
}
func (w *watcher) BufferSaved(b feature.Buffer, text []byte) { w.hear("saved", b, text, w.at[b.N]) }
func (w *watcher) BufferClosed(b feature.Buffer)             { w.hear("closed", b, nil, w.at[b.N]) }

// watched is a window on d with a watcher of its buffers, its files listed.
func watched(t *testing.T, sess *Session, more ...feature.Feature) (*running, *watcher) {
	t.Helper()
	w := &watcher{at: map[int]uint64{}}
	p := standInProduct(t)
	p.Features = func(feature.Core) []feature.Feature { return append([]feature.Feature{w}, more...) }
	r := runTUI(t, sess.As(p.Name).NoOlder(), productOptions(Options{}, p))
	r.waitWithin(t, "the files listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && len(r.h.files.Paths) > 0 && r.h.wsListing == 0 })
	})
	return r, w
}

// take is what w heard since the last take.
func (w *watcher) take(r *running) []string {
	return onLoop(r, func() []string { out := w.heard; w.heard = nil; return out })
}

// hears waits for w to have heard as many as want, and compares.
func (w *watcher) hears(t *testing.T, r *running, what string, want ...string) {
	t.Helper()
	r.waitWithin(t, what, daemonWait, func() bool { return onLoop(r, func() bool { return len(w.heard) >= len(want) }) })
	if got := w.take(r); !slices.Equal(got, want) {
		t.Errorf("%s: heard\n\t%s\nwant\n\t%s", what, strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
	}
	if f := onLoop(r, func() string { return w.fault }); f != "" {
		t.Errorf("%s: %s", what, f)
	}
}

func openIn(r *running, ws, p string) {
	onLoop(r, func() bool { core{r.h}.OpenRef(ws, p); return true })
}

// typeHere types text at the page's cursor, as an edit of the user's is told to the host.
func typeHere(r *running, text string) {
	onLoop(r, func() bool { _, _ = r.h.core.Insert(r.h.core.Cursor(), text); return true })
}

// pausesOver is every pause over: nothing waits to be told.
func pausesOver(t *testing.T, r *running) {
	t.Helper()
	r.waitWithin(t, "the pauses over", daemonWait, func() bool {
		return onLoop(r, func() bool {
			return !slices.ContainsFunc(r.h.buffers, func(b *openBuffer) bool { return b.waiting || b.saving })
		})
	})
}

// TestABuffersLifeIsHeard: the draft the program starts with is opened; a file read into it renames
// it, and a second file opens a draft that it renames. An edit is told after its pause, a save with
// what was written, a buffer behind the page as the page is, and a close once, with nothing after it.
func TestABuffersLifeIsHeard(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n", "b.md", "b\n"}})
	r, w := watched(t, NewSession(d.sock, nil))
	w.hears(t, r, "the start", `opened 1 draft ""`)
	openIn(r, "kb", "a.md")
	w.hears(t, r, "a file in the first draft", `renamed from draft, 1 kb:a.md "a\n"`)
	openIn(r, "kb", "b.md")
	w.hears(t, r, "a second file", `opened 2 draft ""`, `renamed from draft, 2 kb:b.md "b\n"`)
	onLoop(r, func() bool { // in one turn: no pause ends in it, however slow the machine
		for _, text := range []string{"x", "y"} {
			_, _ = r.h.core.Insert(r.h.core.Cursor(), text)
		}
		if len(w.heard) != 0 {
			t.Errorf("typing was told before its pause: %q", w.heard)
		}
		return true
	})
	w.hears(t, r, "typing", `changed 2 kb:b.md "xyb\n"`)
	onLoop(r, func() bool { r.h.save(); return true })
	w.hears(t, r, "a save", `saved 2 kb:b.md "xyb\n"`)
	onLoop(r, func() bool { // a buffer that is not shown, by an editor of its own
		b := r.h.bufferNumbered(1)
		_, _ = r.h.editorFor(b).Insert(r.h.editorFor(b).Cursor(), "z")
		r.h.bufferEdited(b)
		if len(w.heard) != 0 {
			t.Errorf("an edit behind the page was told before its pause: %q", w.heard)
		}
		return true
	})
	w.hears(t, r, "an edit behind the page", `changed 1 kb:a.md "za\n"`)
	onLoop(r, func() bool { // closed inside its pause: the pause tells nothing after it
		b := r.h.bufferNumbered(1)
		_, _ = r.h.editorFor(b).Insert(r.h.editorFor(b).Cursor(), "w")
		r.h.bufferEdited(b)
		r.h.dropBuffer(b)
		return true
	})
	w.hears(t, r, "a close", `closed 1 kb:a.md ""`)
	typeHere(r, "1")
	w.hears(t, r, "the other buffer's next pause", `changed 2 kb:b.md "xy1b\n"`)
	pausesOver(t, r)
	if got := w.take(r); len(got) != 0 {
		t.Errorf("heard after all was told: %q", got)
	}
}

// TestASaveIsHeardWithWhatWasWritten: typed on while the file is written, the change is told first and
// the save with the text that was written. An open that fails opens a buffer and closes it.
func TestASaveIsHeardWithWhatWasWritten(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	sess, g := NewSession(d.sock, nil), &held{}
	sess.SetBeforeCall(g.wait)
	r, w := watched(t, sess)
	openIn(r, "kb", "a.md")
	w.hears(t, r, "the open", `opened 1 draft ""`, `renamed from draft, 1 kb:a.md "a\n"`)
	typeHere(r, "1")
	w.hears(t, r, "an edit", `changed 1 kb:a.md "1a\n"`)
	g.shut("doc.write")
	onLoop(r, func() bool { r.h.save(); return true })
	typeHere(r, "2")
	w.hears(t, r, "typing on", `changed 1 kb:a.md "12a\n"`)
	typeHere(r, "3")
	onLoop(r, func() bool { // in one turn: the answer lands before this edit's pause ends
		if !r.h.bufferNumbered(1).waiting {
			t.Error("the last edit is not in its pause")
		}
		return true
	})
	g.open("doc.write")
	got := func() []string {
		r.waitWithin(t, "the save", daemonWait, func() bool {
			return onLoop(r, func() bool {
				return slices.ContainsFunc(w.heard, func(s string) bool { return strings.HasPrefix(s, "saved") })
			})
		})
		return w.take(r)
	}()
	if want := []string{`changed 1 kb:a.md "123a\n"`, `saved 1 kb:a.md "1a\n"`}; !slices.Equal(got, want) {
		t.Errorf("heard %q, want %q", got, want)
	}
	openIn(r, "kb", "gone.md")
	w.hears(t, r, "an open that fails", `opened 2 draft ""`, `closed 2 draft ""`)
}

// TestADraftsFirstSaveIsHeard: the draft is the file first, and then saved, with its text the same and
// with it typed on. A file that is written and not read back is no save of it.
func TestADraftsFirstSaveIsHeard(t *testing.T) {
	for _, c := range []struct {
		name          string
		more, refused bool
		want          []string
	}{
		{"the same text", false, false, []string{`renamed from draft, 1 kb:n.md "text"`, `saved 1 kb:n.md "text"`}},
		{"typed on", true, false, []string{`renamed from draft, 1 kb:n.md "tex+t"`, `saved 1 kb:n.md "text"`}},
		{"not read back", false, true, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
			sess, g := NewSession(d.sock, nil), &held{}
			sess.SetBeforeCall(g.wait)
			var refuse atomic.Bool
			sess.SetCallError(func(method string) error {
				if refuse.Load() && method == "doc.read" {
					return errors.New("not now")
				}
				return nil
			})
			r, w := watched(t, sess)
			typeHere(r, "text")
			w.hears(t, r, "the draft", `opened 1 draft ""`, `changed 1 draft "text"`)
			refuse.Store(c.refused)
			g.shut("doc.write")
			onLoop(r, func() bool { r.h.nameDraft(nil); r.h.createFile("n.md"); return true })
			if c.more {
				typeHere(r, "+")
				w.hears(t, r, "typing on", `changed 1 draft "tex+t"`)
			}
			g.open("doc.write")
			if c.refused {
				r.waitKept(t, "not now")
				pausesOver(t, r)
				if got := w.take(r); slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, "saved") }) {
					t.Errorf("heard %q: a file that the buffer never was is told as saved", got)
				}
				return
			}
			w.hears(t, r, "the save", c.want...)
		})
	}
}

// TestAnEmptyDraftNotReadBackIsNoSaveLater: an empty draft is named, its file written and not read back;
// the file opened after that is read into the same buffer, and is not told as saved.
func TestAnEmptyDraftNotReadBackIsNoSaveLater(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	sess := NewSession(d.sock, nil)
	var refuse atomic.Bool
	sess.SetCallError(func(method string) error {
		if refuse.Load() && method == "doc.read" {
			return errors.New("not now")
		}
		return nil
	})
	r, w := watched(t, sess)
	w.hears(t, r, "the draft", `opened 1 draft ""`)
	refuse.Store(true)
	onLoop(r, func() bool { r.h.nameDraft(nil); r.h.createFile("n.md"); return true })
	r.waitKept(t, "not now")
	refuse.Store(false)
	openIn(r, "kb", "n.md")
	r.waitFile(t, "n.md")
	if got, want := w.take(r), []string{`renamed from draft, 1 kb:n.md ""`}; !slices.Equal(got, want) {
		t.Errorf("heard %q, want %q", got, want)
	}
}

// TestBufferTextIsWhatTheWatchersHeard: a read inside a pause tells that change first, once, and
// neither ends nor restarts another buffer's pause. An edit and its undo in one pause are one change,
// at a greater version; read between the two, they are two. A buffer that is gone is not ok.
func TestBufferTextIsWhatTheWatchersHeard(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n", "b.md", "b\n"}})
	r, w := watched(t, NewSession(d.sock, nil))
	openIn(r, "kb", "a.md")
	w.hears(t, r, "a", `opened 1 draft ""`, `renamed from draft, 1 kb:a.md "a\n"`)
	openIn(r, "kb", "b.md")
	w.hears(t, r, "b", `opened 2 draft ""`, `renamed from draft, 2 kb:b.md "b\n"`)
	before := onLoop(r, func() uint64 { return w.at[2] })
	got := onLoop(r, func() []string {
		one := r.h.bufferNumbered(1)
		_, _ = r.h.editorFor(one).Insert(r.h.editorFor(one).Cursor(), "1")
		r.h.bufferEdited(one)
		_, _ = r.h.core.Insert(r.h.core.Cursor(), "2")
		text, v, ok := core{r.h}.BufferText(2)
		if string(text) != "2b\n" || !ok || v != w.at[2] {
			t.Errorf("read inside the pause: %q at %d (%v), told at %d", text, v, ok, w.at[2])
		}
		_, _, _ = core{r.h}.BufferText(2)
		if !one.waiting {
			t.Error("a read of one buffer ended another's pause")
		}
		return slices.Clone(w.heard)
	})
	if want := []string{`changed 2 kb:b.md "2b\n"`}; !slices.Equal(got, want) {
		t.Errorf("a read inside the pause told %q, want %q", got, want)
	}
	w.take(r)
	w.hears(t, r, "the other's own pause", `changed 1 kb:a.md "1a\n"`)
	if after := onLoop(r, func() uint64 { return w.at[2] }); after <= before {
		t.Errorf("the version went from %d to %d", before, after)
	}
	for _, read := range []bool{false, true} { // an edit and its undo, in one pause
		want := []string{`changed 2 kb:b.md "2b\n"`}
		at := onLoop(r, func() uint64 { return w.at[2] })
		onLoop(r, func() bool {
			_, _ = r.h.core.Insert(r.h.core.Cursor(), "9")
			if read {
				_, _, _ = core{r.h}.BufferText(2)
				want = append([]string{`changed 2 kb:b.md "29b\n"`}, want...)
			}
			r.h.core.Undo()
			return true
		})
		w.hears(t, r, fmt.Sprintf("an edit undone, read between: %v", read), want...)
		if now := onLoop(r, func() uint64 { return w.at[2] }); now < at+2 {
			t.Errorf("an edit and its undo took the version from %d to %d", at, now)
		}
	}
	if _, _, ok := (core{r.h}).BufferText(99); ok {
		t.Error("a buffer that never was has a text")
	}
}

// TestAWatcherMayOpenABuffer: one opened from inside a watcher is told after, to all, in one order.
func TestAWatcherMayOpenABuffer(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	second := &secondWatcher{watcher{at: map[int]uint64{}}}
	r, w := watched(t, NewSession(d.sock, nil), second)
	openIn(r, "kb", "a.md")
	r.waitFile(t, "a.md")
	w.take(r)
	onLoop(r, func() bool { second.heard = nil; return true })
	onLoop(r, func() bool {
		w.on = func(what string, b feature.Buffer) {
			if what == "changed" { // from a pause: nothing after it tells of buffers again
				w.on = nil
				r.h.newBuffer()
				r.h.syncBuffers()
				if text, _, ok := (core{r.h}).BufferText(b.N); !ok || string(text) != "xa\n" {
					t.Errorf("read from inside a watcher: %q, %v", text, ok)
				}
			}
		}
		return true
	})
	typeHere(r, "x")
	want := []string{`changed 1 kb:a.md "xa\n"`, `opened 2 draft ""`}
	w.hears(t, r, "both", want...)
	if got := second.take(r); !slices.Equal(got, want) {
		t.Errorf("the second watcher heard %q, want %q", got, want)
	}
}

type secondWatcher struct{ watcher }

func (*secondWatcher) Name() string { return "test-buffers-2" }

// TestAPathThatBecomesKnownIsNoRename: a buffer told before its workspace is listed has no path; the
// listing gives it one and tells nothing. The workspace in another folder is a rename.
func TestAPathThatBecomesKnownIsNoRename(t *testing.T) {
	w := &watcher{at: map[int]uint64{}}
	p := standInProduct(t)
	p.Features = func(feature.Core) []feature.Feature { return []feature.Feature{w} }
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	r := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{}, p))
	r.waitWithin(t, "the files listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && len(r.h.files.Paths) > 0 && r.h.wsListing == 0 })
	})
	openIn(r, "kb", "a.md")
	w.hears(t, r, "the open", `opened 1 draft ""`, `renamed from draft, 1 kb:a.md "a\n"`)
	paths := onLoop(r, func() []string {
		all := slices.Clone(r.h.workspaces.All())
		list := func(root string) string {
			next := slices.Clone(all)
			next[0].root = root
			r.h.showWorkspaceRows(next)
			return r.h.published[1].as.Abs
		}
		r.h.published[1] = published{as: feature.Buffer{N: 1, Ref: r.h.published[1].as.Ref, Kind: r.h.published[1].as.Kind}, open: true, version: r.h.published[1].version}
		return []string{list(all[0].root), fmt.Sprint(len(w.heard)), list(filepath.Join(all[0].root, "moved")), fmt.Sprint(len(w.heard))}
	})
	if paths[1] != "0" || paths[3] != "1" || paths[0] == "" || paths[0] == paths[2] {
		t.Errorf("a path known, and then another: %q; want one event, for the second", paths)
	}
}

// TestTheFirstDraftIsHeardWithNoDaemon: the draft is open and heard of before any daemon answers, and
// so is what is typed in it.
func TestTheFirstDraftIsHeardWithNoDaemon(t *testing.T) {
	t.Parallel()
	w := &watcher{at: map[int]uint64{}}
	p := standInProduct(t)
	p.Features = func(feature.Core) []feature.Feature { return []feature.Feature{w} }
	r := runTUI(t, NewSession("unused", nil), productOptions(Options{}, p))
	if got := w.take(r); !slices.Equal(got, []string{`opened 1 draft ""`}) {
		t.Errorf("at the start: heard %q", got)
	}
	typeHere(r, "x")
	w.hears(t, r, "typing", `changed 1 draft "x"`)
}

// early is a watcher that uses its host from the first event on, and hears the start.
type early struct {
	watcher
	c feature.Core
}

func (e *early) Started() { e.heard = append(e.heard, "started") }
func (e *early) BufferOpened(b feature.Buffer, text []byte, v uint64) {
	e.watcher.BufferOpened(b, text, v)
	if got, _, ok := e.c.BufferText(b.N); !ok || string(got) != string(text) {
		e.fault = fmt.Sprintf("the host reads %q (%v) as %q is opened", got, ok, text)
	}
	e.c.Notify("a buffer is open")
}

// TestTheFirstBufferIsToldOnTheLoop: a program that is built and not run tells nothing. Run, the first
// draft is told of with the host whole, so that a watcher may use it, and before the features' start.
func TestTheFirstBufferIsToldOnTheLoop(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	w := &early{watcher: watcher{at: map[int]uint64{}}}
	p := standInProduct(t)
	p.Features = func(c feature.Core) []feature.Feature { w.c = c; return []feature.Feature{w} }
	built, err := New(NewSession("unused", nil), LaunchOptions{}.with(tuicore.NewTestBackend(100, 30), p))
	if err != nil {
		t.Fatal(err)
	}
	built.syncBuffers() // as a script read while the program is built may have it
	if len(w.heard) != 0 {
		t.Errorf("built, and not run: heard %q", w.heard)
	}
	built.cancel()
	r := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{}, p))
	r.waitWithin(t, "the start", daemonWait, func() bool { return onLoop(r, func() bool { return slices.Contains(w.heard, "started") }) })
	if got := onLoop(r, func() []string { return w.heard }); !slices.Equal(got, []string{`opened 1 draft ""`, "started"}) {
		t.Errorf("heard %q", got)
	}
	if f := onLoop(r, func() string { return w.fault }); f != "" || r.said("a buffer is open") != 1 {
		t.Errorf("from inside the first event: %q, and its notice said %d times", f, r.said("a buffer is open"))
	}
}

// with is o's options for a program built by hand.
func (o LaunchOptions) with(b tuicore.Backend, p *Product) Options {
	return productOptions(o.options(b), p)
}

// TestAWorkspacesFateIsToldOnce: a workspace renamed, here or by another client, is one rename of each
// file of it, the same file on disk; one removed closes a clean buffer and makes a draft of a dirty
// one. Neither is heard as a file that lost its place.
func TestAWorkspacesFateIsToldOnce(t *testing.T) {
	for _, here := range []bool{true, false} {
		t.Run(map[bool]string{true: "here", false: "by another client"}[here], func(t *testing.T) {
			t.Parallel()
			ka := fileDir(t, "a.md", "a\n", "b.md", "b\n")
			d := startManaged(t, map[string]string{"ka": ka})
			w := &watcher{at: map[int]uint64{}}
			var places []string
			w.on = func(_ string, b feature.Buffer) { places = append(places, b.Abs) }
			p := standInProduct(t)
			p.Features = func(feature.Core) []feature.Feature { return []feature.Feature{w} }
			r := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{}, p))
			r.waitWithin(t, "ka entered", daemonWait, func() bool {
				return onLoop(r, func() bool { return r.h.entered && len(r.h.files.Paths) > 0 && r.h.wsListing == 0 })
			})
			openIn(r, "ka", "a.md")
			w.hears(t, r, "a", `opened 1 draft ""`, `renamed from draft, 1 ka:a.md "a\n"`)
			openIn(r, "ka", "b.md")
			w.hears(t, r, "b", `opened 2 draft ""`, `renamed from draft, 2 ka:b.md "b\n"`)
			other := anotherClient(t, d.sock)
			onLoop(r, func() bool { places = nil; return true })
			if here {
				onLoop(r, func() bool {
					sent := r.h.wsHeld("ka")
					if _, err := other.Call(context.Background(), "workspace.rename", "ka", "ka2"); err != nil {
						t.Error(err)
					}
					r.h.saved(sent, map[string]any{"name": "ka2"})
					return true
				})
			} else {
				renamedOn(t, r, other, "ka", "ka2")
			}
			w.hears(t, r, "the rename", `renamed from ka:a.md, 1 ka2:a.md "a\n"`, `renamed from ka:b.md, 2 ka2:b.md "b\n"`)
			r.waitWithin(t, "listed again", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.wsListing == 0 }) })
			if got, want := onLoop(r, func() []string { return places }), []string{filepath.Join(ka, "a.md"), filepath.Join(ka, "b.md")}; !slices.Equal(got, want) {
				t.Errorf("renamed, the files are at %q, want %q", got, want)
			}
			typeHere(r, "x")
			w.hears(t, r, "an edit", `changed 2 ka2:b.md "xb\n"`)
			if _, err := other.Call(context.Background(), "workspace.remove", "ka2"); err != nil {
				t.Fatal(err)
			}
			onLoop(r, func() bool {
				r.h.applyEvents([]peerEvent{{seq: 2, kind: "workspace.removed", workspace: "ka2", client: "another"}})
				return true
			})
			w.hears(t, r, "the removal", `closed 1 ka2:a.md ""`, `renamed from ka2:b.md, 2 draft "xb\n"`)
			r.waitWithin(t, "listed after it", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.wsListing == 0 }) })
			if got := w.take(r); len(got) != 0 {
				t.Errorf("heard after the removal: %q", got)
			}
		})
	}
}

// TestASaveIsOfItsOwnFile: a draft was written, and is not read back yet. Another file read into the
// buffer first is told as that file, and not as saved; a buffer closed by what the save was for is told
// as closed, and nothing after it.
func TestASaveIsOfItsOwnFile(t *testing.T) {
	for _, closes := range []bool{false, true} {
		t.Run(map[bool]string{false: "another file", true: "save and close"}[closes], func(t *testing.T) {
			t.Parallel()
			d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
			g, at := &held{}, make(chan struct{}, 16)
			sess := NewSession(d.sock, nil)
			sess.SetBeforeCall(func(method string, params []any) {
				if method == "doc.read" && len(params) > 1 && params[1] == "n.md" { // not the name picker's preview of another
					at <- struct{}{}
					g.wait(method, nil)
				}
			})
			r, w := watched(t, sess)
			typeHere(r, "text")
			w.hears(t, r, "the draft", `opened 1 draft ""`, `changed 1 draft "text"`)
			g.shut("doc.read")
			onLoop(r, func() bool {
				b := r.h.active
				r.h.nameDraft(func() {
					if closes {
						r.h.dropBuffer(b)
					}
				})
				r.h.createFile("n.md")
				return true
			})
			select {
			case <-at:
			case <-time.After(daemonWait):
				t.Fatal("the file was never read back")
			}
			if closes {
				g.open("doc.read")
				w.hears(t, r, "the close", `closed 1 draft ""`, `opened 2 draft ""`)
			} else {
				onLoop(r, func() bool { r.h.loadInto(r.h.active, "kb", "a.md", nil, false, nil); return true })
				g.open("doc.read")
				w.hears(t, r, "the other file", `renamed from draft, 1 kb:a.md "a\n"`)
			}
			pausesOver(t, r)
			if got := w.take(r); len(got) != 0 {
				t.Errorf("heard after it: %q", got)
			}
		})
	}
}

// TestAFirstSaveAcrossARename: a draft is written, and its workspace renamed before it is read back. It is
// told as the file under the new name, and then as saved.
func TestAFirstSaveAcrossARename(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n")})
	g, at := &held{}, make(chan struct{}, 16)
	sess := NewSession(d.sock, nil)
	sess.SetBeforeCall(func(method string, params []any) {
		if method == "doc.read" && len(params) > 1 && params[1] == "n.md" { // not the name picker's preview of another
			at <- struct{}{}
			g.wait(method, nil)
		}
	})
	r, w := watched(t, sess)
	typeHere(r, "text")
	w.hears(t, r, "the draft", `opened 1 draft ""`, `changed 1 draft "text"`)
	other := anotherClient(t, d.sock)
	g.shut("doc.read")
	onLoop(r, func() bool { r.h.nameDraft(nil); r.h.createFile("n.md"); return true })
	select {
	case <-at:
	case <-time.After(daemonWait):
		t.Fatal("the file was never read back")
	}
	renamedOn(t, r, other, "ka", "ka2")
	g.open("doc.read")
	w.hears(t, r, "the save", `renamed from draft, 1 ka2:n.md "text"`, `saved 1 ka2:n.md "text"`)
}

// TestAWatcherReachesTheOthersBuffers: from inside an event a watcher edits the same buffer, reads
// another whose change waits, and closes a third. The edit and the waiting change are told after their
// own pauses, once; the third is closed for both watchers, and nothing of it is told after that.
func TestAWatcherReachesTheOthersBuffers(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n", "b.md", "b\n", "c.md", "c\n"}})
	second := &secondWatcher{watcher{at: map[int]uint64{}}}
	r, w := watched(t, NewSession(d.sock, nil), second)
	for _, p := range []string{"c.md", "b.md", "a.md"} { // 1, 2 and 3: a, told of last, is closed from b's
		openIn(r, "kb", p)
		r.waitFile(t, p)
	}
	w.take(r)
	onLoop(r, func() bool {
		second.heard = nil
		edit := func(n int, text string) {
			b := r.h.bufferNumbered(n)
			_, _ = r.h.editorFor(b).Insert(r.h.editorFor(b).Cursor(), text)
			r.h.bufferEdited(b)
		}
		w.on = func(what string, b feature.Buffer) {
			if what != "changed" || b.N != 1 {
				return
			}
			w.on = nil
			if text, _, ok := (core{r.h}).BufferText(2); !ok || string(text) != "2b\n" || !r.h.bufferNumbered(2).waiting {
				t.Errorf("read from inside: %q (%v), waiting %v", text, ok, r.h.bufferNumbered(2).waiting)
			}
			edit(1, "again")
			r.h.dropBuffer(r.h.bufferNumbered(3))
			if !r.h.bufferNumbered(1).waiting {
				t.Error("an edit made inside an event of its buffer lost its pause")
			}
		}
		edit(3, "3")
		edit(2, "2")
		edit(1, "1")
		r.h.bufferNumbered(3).waiting = false // due in the same run as the first
		r.h.tellBuffers(r.h.bufferNumbered(1))
		return true
	})
	r.waitWithin(t, "all of it", daemonWait, func() bool { return onLoop(r, func() bool { return len(w.heard) >= 4 }) })
	pausesOver(t, r)
	got := w.take(r)
	if want := []string{`changed 1 kb:c.md "1c\n"`, `closed 3 kb:a.md ""`}; !slices.Equal(got[:2], want) {
		t.Errorf("heard first %q, want %q", got[:2], want)
	}
	rest := slices.Sorted(slices.Values(got[2:])) // two buffers' pauses, begun together: either may end first
	if want := []string{`changed 1 kb:c.md "1againc\n"`, `changed 2 kb:b.md "2b\n"`}; !slices.Equal(rest, want) {
		t.Errorf("heard after them %q, want %q", rest, want)
	}
	if other := second.take(r); !slices.Equal(other, got) {
		t.Errorf("the second watcher heard %q, the first %q", other, got)
	}
}

// TestAReadIsWhatAllHaveHeard: a read from outside has a waiting change told, and a watcher that hears
// it edits that same buffer, or closes it. The read is of what both have heard, at the version they
// have, and the edit is told after its own pause; the closed buffer is gone. So it is when what the
// watcher hears is another buffer's, and the one read has nothing waiting.
func TestAReadIsWhatAllHaveHeard(t *testing.T) {
	for _, c := range []struct {
		name   string
		hears  int // the buffer whose change the watcher answers
		closes bool
		heard  []string // by the time the read is over
		after  []string
	}{
		{"edited", 2, false, []string{`changed 2 kb:b.md "2b\n"`}, []string{`changed 2 kb:b.md "2againb\n"`}},
		{"closed", 2, true, []string{`changed 2 kb:b.md "2b\n"`, `closed 2 kb:b.md ""`}, nil},
		{"edited at another's", 1, false, []string{`changed 1 kb:a.md "1a\n"`, `changed 2 kb:b.md "againb\n"`}, nil},
		{"edited at a later one's", 3, false, []string{`changed 3 kb:c.md "3c\n"`}, []string{`changed 2 kb:b.md "againb\n"`}},
		{"closed at another's", 3, true, []string{`changed 3 kb:c.md "3c\n"`, `closed 2 kb:b.md ""`}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n", "b.md", "b\n", "c.md", "c\n"}})
			second := &secondWatcher{watcher{at: map[int]uint64{}}}
			r, w := watched(t, NewSession(d.sock, nil), second)
			for _, p := range []string{"a.md", "b.md", "c.md"} { // 1, 2 and 3
				openIn(r, "kb", p)
				r.waitFile(t, p)
			}
			w.take(r)
			onLoop(r, func() bool {
				second.heard = nil
				edit := func(n int, text string) {
					b := r.h.bufferNumbered(n)
					_, _ = r.h.editorFor(b).Insert(r.h.editorFor(b).Cursor(), text)
					if b != r.h.active {
						r.h.bufferEdited(b)
					}
				}
				w.on = func(what string, b feature.Buffer) {
					if what != "changed" || b.N != c.hears {
						return
					}
					w.on = nil
					if c.closes {
						r.h.dropBuffer(r.h.bufferNumbered(2))
						return
					}
					edit(2, "again")
				}
				edit(c.hears, fmt.Sprint(c.hears))
				r.h.bufferNumbered(c.hears).waiting = false // due in the read's own run, whichever it is
				text, v, ok := core{r.h}.BufferText(2)
				switch {
				case ok == c.closes:
					t.Errorf("ok is %v, closed %v", ok, c.closes)
				case ok && (v != w.at[2] || v != second.at[2]):
					t.Errorf("read at %d; the watchers have heard %d and %d", v, w.at[2], second.at[2])
				case ok && c.hears == 2 && string(text) != "2b\n", ok && c.hears == 3 && string(text) != "b\n", ok && c.hears == 1 && string(text) != "againb\n":
					t.Errorf("read %q", text)
				case !ok && (text != nil || v != 0):
					t.Errorf("a buffer that is gone has %q at %d", text, v)
				}
				if !slices.Equal(w.heard, c.heard) {
					t.Errorf("heard %q, want %q", w.heard, c.heard)
				}
				w.heard = nil
				if r.h.reading != nil {
					t.Error("the read is kept")
				}
				return true
			})
			w.hears(t, r, "after the read", c.after...)
			pausesOver(t, r)
			if got := w.take(r); len(got) != 0 {
				t.Errorf("heard after all was told: %q", got)
			}
			if got, want := second.take(r), append(slices.Clone(c.heard), c.after...); !slices.Equal(got, want) {
				t.Errorf("the second watcher heard %q, want %q", got, want)
			}
		})
	}
}

// TestAClosedBufferIsNotToldAsSaved: a write has landed and the change after it is told first. A watcher
// closes the buffer as it hears that change, or as it hears of the file's new name: both hear the
// close, and no save.
func TestAClosedBufferIsNotToldAsSaved(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n", "b.md", "b\n"}})
	second := &secondWatcher{watcher{at: map[int]uint64{}}}
	r, w := watched(t, NewSession(d.sock, nil), second)
	for _, p := range []string{"a.md", "b.md"} {
		openIn(r, "kb", p)
		r.waitFile(t, p)
	}
	w.take(r)
	for _, c := range []struct {
		n    int
		what string
		do   func(b *openBuffer)
		want []string
	}{
		{1, "changed", func(b *openBuffer) {
			_, _ = r.h.editorFor(b).Insert(r.h.editorFor(b).Cursor(), "1")
		}, []string{`changed 1 kb:a.md "1a\n"`, `closed 1 kb:a.md ""`}},
		{2, "renamed from kb:b.md,", func(b *openBuffer) { b.file.path = "n.md" }, []string{`renamed from kb:b.md, 2 kb:n.md "b\n"`, `closed 2 kb:n.md ""`}},
	} {
		onLoop(r, func() bool {
			second.heard = nil
			b := r.h.bufferNumbered(c.n)
			w.on = func(what string, _ feature.Buffer) {
				if what == c.what {
					w.on = nil
					r.h.dropBuffer(b)
				}
			}
			c.do(b)
			r.h.wrote(b, feature.FileRef{WS: b.file.ws, Path: b.file.path}, "written")
			r.h.tellBuffers(b)
			for who, got := range map[string][]string{"the one that closed it": w.heard, "the other": second.heard} {
				if !slices.Equal(got[:min(2, len(got))], c.want) || slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, "saved") }) {
					t.Errorf("%s heard %q, want %q", who, got, c.want)
				}
			}
			w.heard = nil
			return true
		})
	}
}

// TestNoWatcherCostsNothing: with none, no pause is kept and nothing of a buffer is.
func TestNoWatcherCostsNothing(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	r := attached(t, d)
	openIn(r, "kb", "a.md")
	r.waitFile(t, "a.md")
	typeHere(r, "x")
	if onLoop(r, func() bool { return r.h.published != nil || r.h.active.waiting || r.h.active.tellGen != 0 }) {
		t.Error("a window with no watcher keeps what it would tell one")
	}
	if text, _, ok := onLoop3(r, func() ([]byte, uint64, bool) { return core{r.h}.BufferText(1) }); !ok || string(text) != "xa\n" {
		t.Errorf("BufferText with no watcher: %q, %v", text, ok)
	}
}

func onLoop3(r *running, f func() ([]byte, uint64, bool)) (text []byte, v uint64, ok bool) {
	onLoop(r, func() bool { text, v, ok = f(); return true })
	return text, v, ok
}
