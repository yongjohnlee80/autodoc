package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	"github.com/yongjohnlee80/autodoc/core/derived"
	"github.com/yongjohnlee80/autodoc/core/registrations"
	serving "github.com/yongjohnlee80/autodoc/internal/daemon"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// TestAnOpenFileFollowsItsRenamedWorkspace: the daemon renames a workspace, by this window's settings
// or by another client, with a file of it shown, one behind it, and unsaved edits in both. Each is
// saved, to the same file on disk, and the way back to a file left under the old name leads to it. A
// file of another workspace is as it was.
func TestAnOpenFileFollowsItsRenamedWorkspace(t *testing.T) {
	for _, here := range []bool{true, false} {
		t.Run(map[bool]string{true: "here", false: "by another client"}[here], func(t *testing.T) {
			t.Parallel()
			ka, kb := fileDir(t, "a.md", "a\n", "b.md", "b\n", "c.md", "c\n"), fileDir(t, "z.md", "z\n")
			d := startManaged(t, map[string]string{"ka": ka, "kb": kb})
			r := runTUI(t, NewSession(d.sock, nil), Options{Workspace: "ka"})
			r.waitWithin(t, "ka entered", daemonWait, func() bool {
				return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && len(r.h.files.Paths) > 0 })
			})
			open := func(ws, p string) {
				t.Helper()
				onLoop(r, func() bool { core{r.h}.OpenRef(ws, p); return true })
				r.waitWithin(t, p, daemonWait, func() bool { return onLoop(r, func() bool { return r.h.file.open && r.h.file.path == p }) })
			}
			edit := func(text string) {
				onLoop(r, func() bool { _, _ = r.h.core.Insert(r.h.core.Cursor(), text); return true })
			}
			open("kb", "z.md")
			open("ka", "c.md")
			open("ka", "a.md")
			edit("1")
			open("ka", "b.md")
			edit("2")
			other := NewSession(d.sock, nil)
			if err := other.Connect(context.Background()); err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			onLoop(r, func() bool { // on the loop: no listing of this window's falls between the two
				if _, err := other.Call(context.Background(), "workspace.rename", "ka", "ka2"); err != nil {
					t.Error(err)
				}
				if here {
					r.h.saved(r.h.wsHeld("ka"), map[string]any{"name": "ka2"})
				} else {
					r.h.applyEvents([]peerEvent{{seq: 1, kind: "workspace.renamed", workspace: "ka", client: "another", detail: "ka2"}})
				}
				return true
			})
			r.waitWithin(t, "the rename", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.ws == "ka2" }) })
			names := onLoop(r, func() map[string]string {
				out := map[string]string{}
				for _, b := range r.h.buffers {
					if b.file.open {
						out[b.file.path] = b.file.ws
					}
				}
				out["the page"] = r.h.page.Ref.WS
				return out
			})
			for p, want := range map[string]string{"a.md": "ka2", "b.md": "ka2", "c.md": "ka2", "z.md": "kb", "the page": "ka2"} {
				if names[p] != want {
					t.Errorf("%s is of the workspace %q, want %q", p, names[p], want)
				}
			}
			for _, c := range []struct{ path, want string }{{"b.md", "2b\n"}, {"a.md", "1a\n"}} {
				onLoop(r, func() bool { core{r.h}.OpenRef("ka2", c.path); r.h.save(); return true })
				r.waitWithin(t, c.path+" saved", daemonWait, func() bool {
					b, _ := os.ReadFile(filepath.Join(ka, c.path))
					return string(b) == c.want
				})
			}
			// a place noted under the old name: c.md, its buffer closed since
			onLoop(r, func() bool {
				r.h.dropBuffer(r.h.bufferOf(feature.FileRef{WS: "ka2", Path: "c.md"}))
				r.h.openRef(refOf(docKey(feature.FileRef{WS: "ka", Path: "c.md"})), false, nil)
				return true
			})
			r.waitWithin(t, "c.md again", daemonWait, func() bool {
				return onLoop(r, func() bool { return r.h.file.open && r.h.file.path == "c.md" && r.h.file.ws == "ka2" })
			})
		})
	}
}

// renamedOn renames a workspace at the daemon, by another client, and has the window hear of it, in one
// turn of its loop.
func renamedOn(t *testing.T, r *running, other *Session, from, to string) {
	t.Helper()
	onLoop(r, func() bool {
		if _, err := other.Call(context.Background(), "workspace.rename", from, to); err != nil {
			t.Error(err)
		}
		r.h.applyEvents([]peerEvent{{seq: 1, kind: "workspace.renamed", workspace: from, client: "another", detail: to}})
		return true
	})
}

// anotherClient is a connection of its own to the daemon.
func anotherClient(t *testing.T, sock string) *Session {
	t.Helper()
	s := NewSession(sock, nil)
	if err := s.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// stillSaves types in the page, the file p beneath root, and saves it, once what was asked again is over
// (a reload replaces what is typed under it): what is on disk is what is in the page.
func stillSaves(t *testing.T, r *running, root, p string) {
	t.Helper()
	r.waitWithin(t, "what is typed after it saved", daemonWait, func() bool {
		now := onLoop(r, func() string {
			if !strings.Contains(r.h.core.Value(), "9") {
				_, _ = r.h.core.Insert(r.h.core.Cursor(), "9")
			}
			if r.h.file.dirty && !r.h.active.saving {
				r.h.save()
			}
			return r.h.core.Value()
		})
		b, _ := os.ReadFile(filepath.Join(root, p))
		return string(b) == now && strings.Contains(now, "9")
	})
}

// TestWhatIsUnderWayFollowsARename: a request that names the workspace is held, on its way out or on its
// way back, while the workspace is renamed. It is asked again by the new name, with no failure told of: a
// write too, which the daemon refused before it began. A write that landed is not made again.
// Whatever it was, the file is still open after it, of the workspace under its new name, and the next
// save lands.
func TestWhatIsUnderWayFollowsARename(t *testing.T) {
	open := func(r *running, p string) { core{r.h}.OpenRef("ka", p) }
	for _, c := range []struct {
		name, verb string
		first      bool // a.md is open before
		begin      func(r *running)
		text       string // what is in the page after it, and on disk after the save
	}{
		{"an open", "doc.read", false, func(r *running) { open(r, "a.md") }, "a\n"},
		{"a reload", "doc.read", true, func(r *running) { r.h.load("ka", "a.md", nil) }, "a\n"},
		{"the check of a reconnect", "doc.read", true, func(r *running) { r.h.recheckBuffer(r.h.active) }, "a\n"},
		{"the check of a change on disk", "doc.read", true, func(r *running) { r.h.diskCheck(r.h.active) }, "a\n"},
		{"a conflict's reload", "doc.read", true, func(r *running) { r.h.reloadShown() }, "a\n"},
		{"a conflict's overwrite", "doc.read", true, func(r *running) {
			_, _ = r.h.core.Insert(r.h.core.Cursor(), "0")
			r.h.file.saveAuth = userAuthority() // as the save that met the conflict left it
			r.h.overwrite()
		}, "0a\n"},
		{"a save", "doc.write", true, func(r *running) {
			_, _ = r.h.core.Insert(r.h.core.Cursor(), "0")
			r.h.save()
		}, "0a\n"},
	} {
		for _, back := range []bool{false, true} {
			t.Run(c.name+map[bool]string{false: ", on its way out", true: ", on its way back"}[back], func(t *testing.T) {
				t.Parallel()
				ka := fileDir(t, "a.md", "a\n")
				d := startManaged(t, map[string]string{"ka": ka})
				g, at := &held{}, make(chan struct{}, 64)
				gate := func(method string) {
					if method == c.verb {
						at <- struct{}{}
					}
					g.wait(method, nil)
				}
				sess := NewSession(d.sock, nil)
				if back {
					sess.SetAfterCall(gate)
				} else {
					sess.SetBeforeCall(func(method string, _ []any) { gate(method) })
				}
				r := runTUI(t, sess, Options{Workspace: "ka"})
				r.waitWithin(t, "ka entered", daemonWait, func() bool {
					return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && len(r.h.files.Paths) > 0 })
				})
				if c.first {
					onLoop(r, func() bool { open(r, "a.md"); return true })
					r.waitFile(t, "a.md")
				}
				other := anotherClient(t, d.sock)
				for len(at) > 0 {
					<-at
				}
				g.shut(c.verb)
				onLoop(r, func() bool { c.begin(r); return true })
				select {
				case <-at:
				case <-time.After(daemonWait):
					t.Fatal("the request was never made")
				}
				renamedOn(t, r, other, "ka", "ka2")
				g.open(c.verb)
				if c.verb == "doc.read" || !back {
					select {
					case <-at:
					case <-time.After(daemonWait):
						t.Fatal("it was not asked again, by the new name")
					}
				}
				r.waitWithin(t, "the file under the new name", daemonWait, func() bool {
					return onLoop(r, func() bool {
						f := r.h.file
						return f.open && f.path == "a.md" && f.ws == "ka2" && !r.h.active.saving && r.h.core.Value() == c.text
					})
				})
				if c.verb == "doc.write" && back && len(at) != 0 {
					t.Error("the write that landed was made again")
				}
				stillSaves(t, r, ka, "a.md")
				if n := r.said("no such workspace"); n != 0 {
					t.Errorf("a failure was told of %d times: the name was only another\n%+v", n, onLoop(r, func() any { return r.h.noticeLog.Items }))
				}
				if n := onLoop(r, func() int { return len(r.h.buffers) }); n != 1 {
					t.Errorf("%d buffers are open, want the one", n)
				}
			})
		}
	}
}

// TestWhatIsUnderWayIsNotAnothersAnswer: a request goes out by the name ka while ka is renamed kb and
// another workspace, with files at the same paths, has the name ka. The daemon refuses a document's request
// there, by the UID; that workspace answers any other. Before the answer comes back it is gone, and kb is
// ka again. The window hears of it all from the event log, or sees the other ka in a listing. The name is
// the one that was asked by, and still the answer is not used: it is asked again, the page is of its own
// file, and the other's is as it was.
func TestWhatIsUnderWayIsNotAnothersAnswer(t *testing.T) {
	typed := func(r *running) { _, _ = r.h.core.Insert(r.h.core.Cursor(), "0") }
	for _, c := range []struct {
		name, verb string
		first      bool // a.md is open before
		begin      func(r *running)
		path, text string // the page after it
		says       string // and what it asks
	}{
		{"an open", "doc.read", false, func(r *running) { core{r.h}.OpenRef("ka", "a.md") }, "a.md", "mine\n", ""},
		{"a reload", "doc.read", true, func(r *running) { r.h.load("ka", "a.md", nil) }, "a.md", "mine\n", ""},
		{"the check of a reconnect", "doc.read", true, func(r *running) { r.h.recheckBuffer(r.h.active) }, "a.md", "mine\n", ""},
		{"the check of a change on disk", "doc.read", true, func(r *running) { r.h.diskCheck(r.h.active) }, "a.md", "mine\n", ""},
		{"a conflict's reload", "doc.read", true, func(r *running) { r.h.reloadShown() }, "a.md", "mine\n", ""},
		{"a conflict's compare", "doc.read", true, func(r *running) { r.h.compare() }, "a.md", "mine\n", "Nothing to merge"},
		{"a conflict's overwrite", "doc.read", true, func(r *running) {
			typed(r)
			r.h.file.saveAuth = userAuthority() // as the save that met the conflict left it
			r.h.overwrite()
		}, "a.md", "0mine\n", ""},
		{"a save", "doc.write", true, func(r *running) { typed(r); r.h.save() }, "a.md", "0mine\n", ""},
		{"a link followed", "graph.resolve", true, func(r *running) { r.h.goToLink(cursorLink{raw: "[[b]]", dest: "b", wiki: true}) }, "b.md", "linked\n", ""},
	} {
		for _, seen := range []bool{false, true} {
			t.Run(c.name+map[bool]string{false: "", true: ", the other listed"}[seen], func(t *testing.T) {
				t.Parallel()
				mine, theirs := fileDir(t, "a.md", "mine\n", "b.md", "linked\n"), fileDir(t, "a.md", "theirs\n")
				d := startManaged(t, map[string]string{"ka": mine})
				g, out, back, polls := &held{}, make(chan struct{}, 64), make(chan struct{}, 64), make(chan struct{}, 1)
				var polling atomic.Bool
				sess := NewSession(d.sock, nil)
				sess.SetBeforeCall(func(method string, _ []any) {
					if method == c.verb {
						out <- struct{}{}
					}
					if method == "sys.events" && polling.CompareAndSwap(true, false) {
						polls <- struct{}{}
					}
					g.wait(method, nil)
				})
				sess.SetAfterCall(func(method string) {
					if method == c.verb {
						back <- struct{}{}
					}
					g.wait("answer of "+method, nil)
				})
				reached := func(at chan struct{}, what string) {
					t.Helper()
					select {
					case <-at:
					case <-time.After(daemonWait):
						t.Fatal(what)
					}
				}
				r := runTUI(t, sess, Options{Workspace: "ka"})
				r.waitWithin(t, "ka entered", daemonWait, func() bool {
					return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && len(r.h.files.Paths) > 0 })
				})
				if c.first {
					onLoop(r, func() bool { core{r.h}.OpenRef("ka", "a.md"); return true })
					r.waitFile(t, "a.md")
				}
				other := anotherClient(t, d.sock)
				call := func(verb string, params ...any) {
					t.Helper()
					if _, err := other.Call(context.Background(), verb, params...); err != nil {
						t.Fatalf("%s %v: %v", verb, params, err)
					}
				}
				for _, at := range []chan struct{}{out, back} {
					for len(at) > 0 {
						<-at
					}
				}
				// the window hears of it all at once, before the answer: from here a poll waits at the gate, and
				// one is out at a time, so none is under way
				g.shut("sys.events")
				polling.Store(true)
				reached(polls, "the window never asked for the events")
				g.shut(c.verb)
				onLoop(r, func() bool { c.begin(r); return true })
				reached(out, "the request was never made")
				call("workspace.rename", "ka", "kb")
				call("workspace.add", "ka", theirs)
				r.waitWithin(t, "the other ka served", daemonWait, func() bool {
					res, err := other.Call(context.Background(), "doc.read", "ka", "a.md")
					b, _ := feature.AsMap(res)["content"].([]byte)
					return err == nil && string(b) == "theirs\n"
				})
				g.shut("answer of " + c.verb)
				g.open(c.verb)
				reached(back, "the request was never answered")
				if seen {
					r.lists(t)
				}
				call("workspace.remove", "ka")
				call("workspace.rename", "kb", "ka")
				g.open("sys.events")
				r.waitWithin(t, "both renames heard of", daemonWait, func() bool {
					return onLoop(r, func() bool { return len(r.h.wsMoved) >= 4 && !r.h.wsUnsettled && r.h.ws == "ka" })
				})
				for len(out) > 0 {
					<-out
				}
				g.open("answer of " + c.verb)
				reached(out, "it was not asked again")
				r.waitWithin(t, "its own file", daemonWait, func() bool {
					return onLoop(r, func() bool {
						f := r.h.file
						return f.open && f.path == c.path && f.ws == "ka" && !r.h.active.saving && r.h.core.Value() == c.text
					})
				})
				if c.says != "" {
					r.s.WaitForText(t, c.says)
				}
				stillSaves(t, r, mine, c.path)
				if b, _ := os.ReadFile(filepath.Join(theirs, "a.md")); string(b) != "theirs\n" {
					t.Errorf("the other workspace's file holds %q", b)
				}
			})
		}
	}
}

// TestAConflictsReloadIsNoOlderThanASave: a reload's read of the disk is out while the page is typed in
// and saved. What it brings back is older than the save: the page keeps its text, and the next save of
// it lands with no conflict.
func TestAConflictsReloadIsNoOlderThanASave(t *testing.T) {
	t.Parallel()
	root := fileDir(t, "a.md", "a\n")
	d := startManaged(t, map[string]string{"ka": root})
	g, back := &held{}, make(chan struct{}, 64)
	sess := NewSession(d.sock, nil)
	sess.SetAfterCall(func(method string) {
		if method == "doc.read" {
			back <- struct{}{}
		}
		g.wait(method, nil)
	})
	r := runTUI(t, sess, Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && len(r.h.files.Paths) > 0 })
	})
	onLoop(r, func() bool { core{r.h}.OpenRef("ka", "a.md"); return true })
	r.waitFile(t, "a.md")
	for len(back) > 0 {
		<-back
	}
	saves := func(text, want string) {
		t.Helper()
		onLoop(r, func() bool { _, _ = r.h.core.Insert(r.h.core.Cursor(), text); r.h.save(); return true })
		r.waitWithin(t, want+" saved", daemonWait, func() bool {
			b, _ := os.ReadFile(filepath.Join(root, "a.md"))
			return string(b) == want && onLoop(r, func() bool { return !r.h.active.saving && !r.h.file.dirty })
		})
	}
	g.shut("doc.read")
	onLoop(r, func() bool { r.h.reloadShown(); return true })
	select {
	case <-back:
	case <-time.After(daemonWait):
		t.Fatal("the reload never read the file")
	}
	saves("1", "1a\n")
	checks := onLoop(r, func() uint64 { return r.h.active.diskGen })
	g.open("doc.read")
	r.waitWithin(t, "the reload's answer", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.active.diskGen != checks || r.h.core.Value() != "1a\n" })
	})
	saves("2", "12a\n")
}

// TestAQuestionAnsweredAfterARename: how to open an HTML file is asked, its workspace is renamed and
// another takes its name, and then it is answered: the file is the first one's. So is it when the open
// file is asked for the other way.
func TestAQuestionAnsweredAfterARename(t *testing.T) {
	t.Parallel()
	mine, theirs := fileDir(t, "p.html", "<p>mine</p>\n"), fileDir(t, "p.html", "<p>theirs</p>\n")
	reg, err := registrations.New(nil, registrations.Documents(derived.MaxContainer, derived.MaxText))
	if err != nil {
		t.Fatal(err)
	}
	d := startManagedIncludes(t, map[string]string{"ka": mine}, []string{"**/*.html"}, serving.Options{Registrations: reg}, serving.Supplied{})
	r := runTUI(t, NewSession(d.sock, nil), Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 })
	})
	other := anotherClient(t, d.sock)
	answered := func(from, to, how string, raw bool, begin func()) {
		t.Helper()
		onLoop(r, func() bool { begin(); return true })
		if onLoop(r, func() bool { return r.h.htmlAsk == nil }) {
			t.Fatal("nothing is asked")
		}
		renamedOn(t, r, other, from, to)
		if _, err := other.Call(context.Background(), "workspace.add", from, theirs); err != nil {
			t.Fatal(err)
		}
		onLoop(r, func() bool { r.h.loadWorkspaces(); return true })
		r.waitWithin(t, "the other "+from, daemonWait, func() bool { return onLoop(r, func() bool { return r.h.rootOf(from) == theirs }) })
		onLoop(r, func() bool { r.h.openHTMLAs(how); return true })
		r.waitWithin(t, "p.html of "+to, daemonWait, func() bool {
			return onLoop(r, func() bool {
				return r.h.file.open && r.h.file.ws == to && r.h.file.raw == raw && strings.Contains(r.h.core.Value(), "mine")
			})
		})
	}
	answered("ka", "kb", "raw", true, func() { core{r.h}.OpenRef("ka", "p.html") })
	if _, err := other.Call(context.Background(), "workspace.remove", "ka"); err != nil { // one root is one workspace's
		t.Fatal(err)
	}
	onLoop(r, func() bool { r.h.activate(r.h.newBuffer()); return true }) // away from it: shown already, nothing is asked
	answered("kb", "kc", "simplified", false, func() { core{r.h}.OpenRef("kb", "p.html") })
}

// TestANameBetweenMayBeAnothers: ka is renamed kb and then kc, and another workspace is made by the name
// kb, with a file of the same path. A place noted in ka leads to kc's file, and what is typed there is
// saved in kc; the other workspace's file is as it was. A place noted in kb is the workspace's of that name.
func TestANameBetweenMayBeAnothers(t *testing.T) {
	t.Parallel()
	mine, theirs := fileDir(t, "same.md", "mine\n", "x.md", "x\n"), fileDir(t, "same.md", "theirs\n")
	d := startManaged(t, map[string]string{"ka": mine})
	r := runTUI(t, NewSession(d.sock, nil), Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && len(r.h.files.Paths) > 0 })
	})
	other := anotherClient(t, d.sock)
	renamedOn(t, r, other, "ka", "kb")
	renamedOn(t, r, other, "kb", "kc")
	if _, err := other.Call(context.Background(), "workspace.add", "kb", theirs); err != nil {
		t.Fatal(err)
	}
	onLoop(r, func() bool { r.h.loadWorkspaces(); return true })
	r.waitWithin(t, "the other kb listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.rootOf("kb") != "" && r.h.rootOf("kc") != "" })
	})
	shown := func(from, ws, text string) {
		t.Helper()
		onLoop(r, func() bool {
			r.h.openRef(refOf(docKey(feature.FileRef{WS: from, Path: "same.md"})), false, nil)
			return true
		})
		r.waitWithin(t, "same.md of "+ws, daemonWait, func() bool {
			return onLoop(r, func() bool { return r.h.file.open && r.h.file.ws == ws && r.h.core.Value() == text })
		})
	}
	shown("ka", "kc", "mine\n")
	onLoop(r, func() bool { _, _ = r.h.core.Insert(r.h.core.Cursor(), "typed "); r.h.save(); return true })
	r.waitWithin(t, "the save", daemonWait, func() bool {
		b, _ := os.ReadFile(filepath.Join(mine, "same.md"))
		return string(b) == "typed mine\n"
	})
	if b, _ := os.ReadFile(filepath.Join(theirs, "same.md")); string(b) != "theirs\n" {
		t.Errorf("the other workspace's file holds %q", b)
	}
	shown("kb", "kb", "theirs\n")
}

// TestANameLeadsToTheWorkspaceThatHadIt: a noted name is followed only while no workspace has it, over
// as many renames as there were, and back again. Work under way is held to its own workspace, whoever has
// the name by then, and is void once the name was not known to be that workspace's.
func TestANameLeadsToTheWorkspaceThatHadIt(t *testing.T) {
	r := runTUI(t, NewSession("unused", nil), Options{})
	onLoop(r, func() bool {
		h := r.h
		listed := func(names ...string) { // each a UID and the name it has
			var list []wsInfo
			for i := 0; i < len(names); i += 2 {
				list = append(list, wsInfo{uid: names[i], name: names[i+1], root: "/" + names[i+1], state: "ready"})
			}
			h.takeWorkspaces(list)
		}
		check := func(what, got, want string) {
			if got != want {
				t.Errorf("%s: %q, want %q", what, got, want)
			}
		}
		listed("1", "a", "3", "g")
		early, gone := h.wsHeld("a"), h.wsHeld("g")
		listed("1", "b", "3", "g")
		middle := h.wsHeld("b")
		listed("1", "c", "3", "g")
		check("a, renamed twice", h.wsNow("a"), "c")
		check("b, renamed once", h.wsNow("b"), "c")
		listed("1", "c", "2", "b", "3", "g")
		late := h.wsHeld("b")
		check("a, with another b", h.wsNow("a"), "c")
		check("b, another's by now", h.wsNow("b"), "b")
		listed("1", "c", "2", "d", "3", "g") // the other one
		check("a, with the other b renamed", h.wsNow("a"), "c")
		check("b, the last that had it", h.wsNow("b"), "d")
		check("held from the start", early.name(), "c")
		check("held from between", middle.name(), "c")
		check("held on the other b", late.name(), "d")
		listed("1", "a", "2", "d")
		check("a, back again", h.wsNow("a"), "a")
		check("c, back to a", h.wsNow("c"), "a")
		check("held, and back again", early.name(), "a")
		check("g, gone", h.wsNow("g"), "g")
		since, taken := h.wsHeld("a"), h.wsHeld("e")
		listed("1", "a", "2", "e")
		told := h.wsHeld("a")
		h.namesMayHaveMoved("a")
		for what, c := range map[string]struct {
			w     wsHold
			void  bool
			there bool
		}{"held, and back again": {early, true, true}, "held on the other b": {late, true, true}, "held since": {since, true, true}, "held, its name another's since": {taken, true, true},
			"held, and gone": {gone, true, false}, "held, and the log told of its name": {told, true, true}, "held before a listing said what the names are": {h.wsHeld("a"), true, true}, "in no workspace": {h.wsHeld(""), false, true}} {
			if _, there := c.w.now(); c.w.void() != c.void || there != c.there {
				t.Errorf("%s: void %v, want %v; there %v, want %v", what, c.w.void(), c.void, there, c.there)
			}
		}
		asked := 0
		told.again(func() { asked++ })
		if asked != 0 {
			t.Error("asked again before a listing said what the name is now")
		}
		listed("1", "a", "2", "e")
		if told.again(func() { asked++ }); asked != 2 {
			t.Errorf("asked %d times, want 2", asked)
		}
		if h.wsHeld("a").void() {
			t.Error("void, and held after the listing")
		}
		check("z, never renamed", h.wsNow("z"), "z")
		check("no workspace", h.wsHeld("").name(), "")
		return true
	})
}

// gated is a session on d whose events the window hears when the test lets it: hush returns once no
// poll of the event log is under way, and the next waits for hear.
type gated struct {
	*Session
	g       held
	polling atomic.Bool
	polls   chan struct{}
}

func gatedSession(sock string) *gated {
	x := &gated{Session: NewSession(sock, nil), polls: make(chan struct{}, 1)}
	x.SetBeforeCall(func(method string, params []any) {
		if method == "sys.events" && x.polling.CompareAndSwap(true, false) {
			x.polls <- struct{}{}
		}
		x.g.wait(method, params)
	})
	return x
}

func (x *gated) hush(t *testing.T) {
	t.Helper()
	x.g.shut("sys.events")
	x.polling.Store(true)
	select {
	case <-x.polls: // one poll is out at a time, and it is at the gate
	case <-time.After(daemonWait):
		t.Fatal("the window never asked for the events")
	}
}

func (x *gated) hear() { x.g.open("sys.events") }

// relay stands between a window and its daemon, so that a test can cut their connection.
type relay struct {
	sock string
	mu   sync.Mutex // held while it is cut: a connection made then waits
	open []net.Conn
	list sync.Mutex
}

func relayTo(t *testing.T, sock string) *relay {
	t.Helper()
	dir, err := os.MkdirTemp("", "adr")
	if err != nil {
		t.Fatal(err)
	}
	x := &relay{sock: ipc.ScratchAddr(dir, "r.sock")}
	ln, err := ipc.Listen(x.sock, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close(); x.drop(); _ = os.RemoveAll(dir) })
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				x.mu.Lock()
				defer x.mu.Unlock()
				out, err := ipc.Dial(context.Background(), sock)
				if err != nil {
					_ = in.Close()
					return
				}
				x.list.Lock()
				x.open = append(x.open, in, out)
				x.list.Unlock()
				for _, c := range [][2]net.Conn{{in, out}, {out, in}} {
					go func() {
						_, _ = io.Copy(c[0], c[1])
						_, _ = c[0].Close(), c[1].Close()
					}()
				}
			}()
		}
	}()
	return x
}

func (x *relay) drop() {
	x.list.Lock()
	defer x.list.Unlock()
	for _, c := range x.open {
		_ = c.Close()
	}
	x.open = nil
}

// cut ends every connection, runs while away, and then lets new ones through.
func (x *relay) cut(away func()) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.drop()
	away()
}

// lists has the window list the workspaces, and waits for the answer to be dealt with.
func (r *running) lists(t *testing.T) {
	t.Helper()
	onLoop(r, func() bool { r.h.loadWorkspaces(); return true })
	r.waitWithin(t, "the listing", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.wsListing == 0 }) })
}

// openWith opens p of the workspace ws and types text in it.
func (r *running) openWith(t *testing.T, ws, p, text string) {
	t.Helper()
	onLoop(r, func() bool { core{r.h}.OpenRef(ws, p); return true })
	r.waitWithin(t, ws+"'s "+p, daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.ws == ws && r.h.file.open && r.h.file.ws == ws && r.h.file.path == p })
	})
	if text != "" {
		onLoop(r, func() bool { _, _ = r.h.core.Insert(r.h.core.Cursor(), text); return true })
	}
}

// opened are the files open and the drafts with text: the workspace of each, its path, and its text.
func (r *running) opened() []string {
	return onLoop(r, func() []string {
		var out []string
		for _, b := range r.h.buffers {
			switch {
			case b.file.open:
				out = append(out, b.file.ws+":"+b.file.path+" "+b.buf.Value())
			case b.file.dirty:
				out = append(out, "draft "+b.buf.Value())
			}
		}
		slices.Sort(out)
		return out
	})
}

// TestANameTakenFromOneRemoved: the workspace ka is removed and kb gets its name. Every order of it: by
// another client, or by this window, which knows of its own rename before it hears of the removal; the
// event log heard first, or a listing, or neither, the connection away as it happened; the window in either
// of the two, or in a third. Files of both are
// open, one of each unsaved. kb's stay open under the name ka and are saved there; ka's are ka's no more,
// the clean one closed and the unsaved one a draft, so nothing typed for the one is written to the other.
// The window is in a workspace there is, and hears what other clients do next.
func TestANameTakenFromOneRemoved(t *testing.T) {
	for _, own := range []bool{false, true} {
		for _, first := range []string{"events", "a listing", "a reconnect"} {
			if own && first == "a reconnect" {
				continue // with no connection it renames nothing
			}
			for _, in := range []string{"ka", "kb", "kd"} {
				name := map[bool]string{false: "by another client", true: "by this window"}[own] + ", " + first + " first, in " + in
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					mine := fileDir(t, "a.md", "mine a\n", "b.md", "mine b\n", "mine.md", "m\n")
					theirs := fileDir(t, "a.md", "theirs a\n", "b.md", "theirs b\n", "theirs.md", "t\n")
					d := startManaged(t, map[string]string{"ka": theirs, "kb": mine, "kd": fileDir(t, "d.md", "d\n")})
					between := relayTo(t, d.sock)
					sess := gatedSession(between.sock)
					r := runTUI(t, sess.Session, Options{Workspace: "kb"})
					r.waitWithin(t, "all listed", daemonWait, func() bool {
						return onLoop(r, func() bool {
							return r.h.entered && r.h.rootOf("ka") != "" && r.h.rootOf("kb") != "" && r.h.wsListing == 0
						})
					})
					r.openWith(t, "ka", "a.md", "")
					r.openWith(t, "ka", "b.md", "0")
					r.openWith(t, "kb", "a.md", "7")
					want := []string{"draft 0theirs b\n", "kc:a.md 7mine a\n"}
					switch in {
					case "ka":
						r.openWith(t, "ka", "a.md", "")
					case "kd":
						r.openWith(t, "kd", "d.md", "")
						want = append(want, "kd:d.md d\n")
					}
					other := anotherClient(t, d.sock)
					by := other
					if own {
						by = sess.Session
					}
					both := func() {
						if _, err := other.Call(context.Background(), "workspace.remove", "ka"); err != nil {
							t.Error(err)
						}
						if _, err := by.Call(context.Background(), "workspace.rename", "kb", "ka"); err != nil {
							t.Error(err)
						}
					}
					if first == "a reconnect" {
						between.cut(both)
					} else {
						sess.hush(t)
						both()
						if first == "a listing" {
							r.lists(t)
						}
						if own {
							onLoop(r, func() bool { r.h.saved(r.h.wsHeld("kb"), map[string]any{"name": "ka"}); return true })
						}
						sess.hear()
					}
					r.waitWithin(t, "in a workspace there is", daemonWait, func() bool {
						return onLoop(r, func() bool {
							has := func(p string) bool { return slices.Contains(r.h.files.Paths, p) }
							if in == "kd" {
								return r.h.ws == "kd" && r.h.entered && r.h.rootOf("ka") == mine && has("d.md")
							}
							return r.h.ws == "ka" && r.h.entered && r.h.rootOf("ka") == mine && has("mine.md") && !has("theirs.md")
						})
					})
					if _, err := other.Call(context.Background(), "workspace.rename", "ka", "kc"); err != nil {
						t.Fatal(err)
					}
					r.waitWithin(t, "the next rename", daemonWait, func() bool {
						return onLoop(r, func() bool { return r.h.rootOf("kc") == mine && r.h.wsListing == 0 && !r.h.wsUnsettled })
					})
					if got := r.opened(); !slices.Equal(got, want) {
						t.Errorf("open are %q, want %q", got, want)
					}
					onLoop(r, func() bool { core{r.h}.OpenRef("kc", "a.md"); r.h.save(); return true })
					r.waitWithin(t, "its save", daemonWait, func() bool {
						b, _ := os.ReadFile(filepath.Join(mine, "a.md"))
						return string(b) == "7mine a\n"
					})
					for p, want := range map[string]string{filepath.Join(mine, "b.md"): "mine b\n", filepath.Join(theirs, "a.md"): "theirs a\n", filepath.Join(theirs, "b.md"): "theirs b\n"} {
						if b, _ := os.ReadFile(p); string(b) != want {
							t.Errorf("%s holds %q, want %q", p, b, want)
						}
					}
				})
			}
		}
	}
}

// TestANameGivenToANewOne: ka is removed and another folder is added by that name, heard of by the log
// first or by a listing, with the window in ka or not. What was open from the one that went is not the
// new one's, though the store gives the new one the number of the one that went: the UID tells them apart.
func TestANameGivenToANewOne(t *testing.T) {
	for _, listed := range []bool{false, true} {
		for _, in := range []string{"ka", "aa"} {
			t.Run(map[bool]string{false: "events", true: "a listing"}[listed]+" first, in "+in, func(t *testing.T) {
				t.Parallel()
				next := fileDir(t, "a.md", "new a\n", "b.md", "new b\n", "new.md", "n\n")
				d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n", "b.md", "b\n"), "aa": fileDir(t, "d.md", "d\n")})
				sess := gatedSession(d.sock)
				r := runTUI(t, sess.Session, Options{Workspace: "ka"})
				r.waitWithin(t, "both listed", daemonWait, func() bool {
					return onLoop(r, func() bool {
						return r.h.entered && r.h.rootOf("ka") != "" && r.h.rootOf("aa") != "" && r.h.wsListing == 0
					})
				})
				r.openWith(t, "ka", "a.md", "")
				r.openWith(t, "ka", "b.md", "0")
				want := []string{"draft 0b\n"}
				if in == "aa" {
					r.openWith(t, "aa", "d.md", "")
					want = append([]string{"aa:d.md d\n"}, want...)
				}
				number := func() int64 {
					return onLoop(r, func() int64 {
						for _, w := range r.h.workspaces.All() {
							if w.name == "ka" {
								return w.id
							}
						}
						return 0
					})
				}
				was := number()
				other := anotherClient(t, d.sock)
				sess.hush(t)
				if _, err := other.Call(context.Background(), "workspace.remove", "ka"); err != nil {
					t.Fatal(err)
				}
				if _, err := other.Call(context.Background(), "workspace.add", "ka", next); err != nil {
					t.Fatal(err)
				}
				if listed {
					r.lists(t)
				}
				sess.hear()
				r.waitWithin(t, "the new one listed", daemonWait, func() bool {
					return onLoop(r, func() bool { return r.h.rootOf("ka") == next && r.h.entered && r.h.wsListing == 0 })
				})
				if now := number(); now != was || was == 0 {
					t.Errorf("the new one is number %d, the old one was %d: this is to be the case of one number for both", now, was)
				}
				if got := r.opened(); !slices.Equal(got, want) {
					t.Errorf("open are %q, want %q", got, want)
				}
			})
		}
	}
}

// TestAListingAheadOfTheRename: another client renames the workspace in use, and a listing says so before
// the event log does. The file open in it, unsaved, follows at once and is no draft, and hearing of the
// rename after that changes nothing.
func TestAListingAheadOfTheRename(t *testing.T) {
	t.Parallel()
	root := fileDir(t, "a.md", "a\n")
	d := startManaged(t, map[string]string{"ka": root})
	sess := gatedSession(d.sock)
	r := runTUI(t, sess.Session, Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 && len(r.h.files.Paths) > 0 })
	})
	r.openWith(t, "ka", "a.md", "1")
	epoch := onLoop(r, func() uint64 { return uint64(r.h.epoch) })
	at := func(when string) {
		t.Helper()
		if got := onLoop(r, func() string { return fmt.Sprint(r.h.ws, " ", r.h.file.ws, " ", r.h.file.open, " ", r.h.file.dirty) }); got != "kb kb true true" {
			t.Errorf("%s: %s", when, got)
		}
		if now := onLoop(r, func() uint64 { return uint64(r.h.epoch) }); now != epoch {
			t.Errorf("%s: the workspace was entered anew, as another", when)
		}
	}
	sess.hush(t)
	if _, err := anotherClient(t, d.sock).Call(context.Background(), "workspace.rename", "ka", "kb"); err != nil {
		t.Fatal(err)
	}
	r.lists(t)
	at("listed")
	sess.hear()
	r.waitWithin(t, "the rename heard of", daemonWait, func() bool {
		return r.said("was renamed") == 1 && onLoop(r, func() bool { return r.h.wsListing == 0 && !r.h.wsUnsettled })
	})
	at("heard of")
	stillSaves(t, r, root, "a.md")
}

// TestARenameNothingTellsOf: this window's own connection renames the workspace in use with no answer
// that says so, as a script's call does. The log tells of it as this window's own, and it is followed all the
// same, with no listing asked for by anyone.
func TestARenameNothingTellsOf(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n")})
	r := runTUI(t, NewSession(d.sock, nil), Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 })
	})
	if _, err := r.h.session.Call(context.Background(), "workspace.rename", "ka", "kb"); err != nil {
		t.Fatal(err)
	}
	r.waitWithin(t, "kb", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.ws == "kb" && r.h.entered && r.h.rootOf("ka") == "" })
	})
}

// TestAWorkspaceDeletedHereLeavesNoFiles: a workspace that is not in use is deleted by this window: its
// unsaved file is asked about first, and none of its files stays open.
func TestAWorkspaceDeletedHereLeavesNoFiles(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n", "b.md", "b\n"), "kd": fileDir(t, "d.md", "d\n")})
	r := runTUI(t, NewSession(d.sock, nil), Options{Workspace: "ka"})
	r.waitWithin(t, "both listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.rootOf("kd") != "" && r.h.wsListing == 0 })
	})
	r.openWith(t, "ka", "a.md", "")
	r.openWith(t, "ka", "b.md", "0")
	r.openWith(t, "kd", "d.md", "")
	onLoop(r, func() bool { r.h.removeWorkspaceConfirmed("ka"); return true })
	r.s.WaitForText(t, "Discard")
	if onLoop(r, func() bool { return r.h.rootOf("ka") == "" }) {
		t.Fatal("deleted before the unsaved file was asked about")
	}
	r.keys(t, key('d'))
	r.waitWithin(t, "ka deleted", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.rootOf("ka") == "" && r.h.wsListing == 0 })
	})
	if got := r.opened(); len(got) != 1 || got[0] != "kd:d.md d\n" {
		t.Errorf("open are %q", got)
	}
}

// TestNoWordOfAWorkspaceSettlesNothing: another client renames ka to kb and gives the name ka to another
// workspace, with files at the same paths, and the listing that is to say so fails. That is no word of any
// workspace: what is open stays, unsaved as it was, and a file asked for by the name ka is not shown, since
// the other one answers. Once a listing says what the names are, it is kb's file. A workspace that is listed
// and not ready is there too.
func TestNoWordOfAWorkspaceSettlesNothing(t *testing.T) {
	t.Parallel()
	mine, theirs := fileDir(t, "a.md", "mine a\n", "b.md", "mine b\n"), fileDir(t, "a.md", "theirs a\n", "b.md", "theirs b\n")
	d := startManaged(t, map[string]string{"ka": mine})
	sess := NewSession(d.sock, nil)
	var fails atomic.Bool
	var listed, read atomic.Int64
	sess.SetCallError(func(method string) error {
		if method == "workspace.list" && fails.Load() {
			listed.Add(1)
			return errors.New("not now")
		}
		return nil
	})
	sess.SetAfterCall(func(method string) {
		if method == "doc.read" {
			read.Add(1)
		}
	})
	r := runTUI(t, sess, Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 && len(r.h.files.Paths) > 0 })
	})
	r.openWith(t, "ka", "a.md", "1")
	fails.Store(true)
	other := anotherClient(t, d.sock)
	for _, c := range [][]any{{"workspace.rename", "ka", "kb"}, {"workspace.add", "ka", theirs}} {
		if _, err := other.Call(context.Background(), c[0].(string), c[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	r.waitWithin(t, "the listing failed", daemonWait, func() bool { return listed.Load() > 0 })
	was := read.Load()
	onLoop(r, func() bool { core{r.h}.OpenRef("ka", "b.md"); return true })
	r.waitWithin(t, "b.md read, and listed again in vain", daemonWait, func() bool {
		return read.Load() > was && listed.Load() > 2 && onLoop(r, func() bool { return len(r.h.wsWaits) > 0 })
	})
	if got := r.opened(); !slices.Equal(got, []string{"ka:a.md 1mine a\n"}) {
		t.Errorf("with no listing, open are %q", got)
	}
	if n := r.said("not now"); n != 1 {
		t.Errorf("the listing's failure was told of %d times, want once", n)
	}
	fails.Store(false)
	r.waitWithin(t, "both files", daemonWait, func() bool {
		return slices.Equal(r.opened(), []string{"kb:a.md 1mine a\n", "kb:b.md mine b\n"})
	})
	onLoop(r, func() bool {
		list := slices.Clone(r.h.workspaces.All())
		for i := range list {
			list[i].state = "error"
		}
		r.h.takeWorkspaces(list)
		return true
	})
	if got := r.opened(); len(got) != 2 {
		t.Errorf("listed, and not ready: open are %q", got)
	}
}

// TestALateAnswerIsNoWordOfTheNamesNow: this window renames ka to kb, and deletes kd, and before the answers
// reach it another client has renamed kb to kc and made new workspaces by the names ka and kd, which a
// listing has told it. The answers come then: the files of each workspace stay as they are, the new ones'
// too, and kc is not kb again for a moment.
func TestALateAnswerIsNoWordOfTheNamesNow(t *testing.T) {
	t.Parallel()
	mine, next := fileDir(t, "a.md", "mine a\n"), fileDir(t, "a.md", "next a\n")
	d := startManaged(t, map[string]string{"ka": mine, "kd": fileDir(t, "d.md", "d\n")})
	g, back := &held{}, make(chan struct{}, 4)
	sess := NewSession(d.sock, nil)
	sess.SetAfterCall(func(method string) {
		if method == "workspace.remove" {
			back <- struct{}{}
			g.wait(method, nil)
		}
	})
	r := runTUI(t, sess, Options{Workspace: "ka"})
	r.waitWithin(t, "both listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.rootOf("kd") != "" && r.h.wsListing == 0 })
	})
	r.openWith(t, "ka", "a.md", "1")
	other := anotherClient(t, d.sock)
	do := func(s *Session, params ...any) {
		t.Helper()
		if _, err := s.Call(context.Background(), params[0].(string), params[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	g.shut("workspace.remove")
	onLoop(r, func() bool { r.h.removeWorkspaceConfirmed("kd"); return true })
	select {
	case <-back:
	case <-time.After(daemonWait):
		t.Fatal("nothing was deleted")
	}
	sent := onLoop(r, func() wsHold { return r.h.wsHeld("ka") })
	do(sess, "workspace.rename", "ka", "kb")
	do(other, "workspace.rename", "kb", "kc")
	do(other, "workspace.add", "ka", next)
	do(other, "workspace.add", "kd", fileDir(t, "d.md", "new d\n"))
	r.lists(t)
	r.openWith(t, "ka", "a.md", "2")
	r.openWith(t, "kd", "d.md", "3")
	want := []string{"ka:a.md 2next a\n", "kc:a.md 1mine a\n", "kd:d.md 3new d\n"}
	settled := func(when string) {
		t.Helper()
		r.waitWithin(t, "settled, "+when, daemonWait, func() bool { return onLoop(r, func() bool { return !r.h.wsUnsettled && r.h.wsListing == 0 }) })
		if got := r.opened(); !slices.Equal(got, want) {
			t.Errorf("%s: open are %q, want %q", when, got, want)
		}
	}
	settled("before the answers")
	if at := onLoop(r, func() string {
		r.h.saved(sent, map[string]any{"name": "kb"})
		now, _ := sent.now()
		return now
	}); at != "kc" {
		t.Errorf("the rename's answer has the workspace listed as %q, want kc as it was", at)
	}
	settled("the rename's answer")
	g.open("workspace.remove")
	r.waitNoticed(t, "deleted workspace kd")
	settled("the removal's answer")
	if ws := onLoop(r, func() string { return r.h.ws }); ws != "kd" {
		t.Errorf("the window is in %q, want kd, the new one", ws)
	}
}

// TestADeletionIsOfTheOneAskedAbout: while Delete… is asked of ka, it is renamed kb and another takes its
// name. Yes deletes kb, and the other stays: also when the window has not heard of it, and asks by the old
// name.
func TestADeletionIsOfTheOneAskedAbout(t *testing.T) {
	t.Parallel()
	for name, heard := range map[string]bool{"the rename heard": true, "not heard": false} {
		t.Run(name, func(t *testing.T) { t.Parallel(); deletionOfOne(t, heard) })
	}
}

func deletionOfOne(t *testing.T, heard bool) {
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n"), "kd": fileDir(t, "d.md", "d\n")})
	sess := gatedSession(d.sock)
	r := runTUI(t, sess.Session, Options{Workspace: "kd"})
	r.waitWithin(t, "both listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.rootOf("ka") != "" && r.h.wsListing == 0 })
	})
	onLoop(r, func() bool { r.h.startRemoveWorkspace(0); return true })
	r.s.WaitForText(t, "ka")
	if !heard {
		sess.hush(t)
		defer sess.hear()
	}
	other := anotherClient(t, d.sock)
	next := fileDir(t, "a.md", "next\n")
	for _, c := range [][]any{{"workspace.rename", "ka", "kb"}, {"workspace.add", "ka", next}} {
		if _, err := other.Call(context.Background(), c[0].(string), c[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	if heard {
		r.waitWithin(t, "the names listed", daemonWait, func() bool {
			return onLoop(r, func() bool { return r.h.rootOf("kb") != "" && r.h.rootOf("ka") == next })
		})
	}
	r.keys(t, key('y'))
	r.waitNoticed(t, "deleted workspace kb")
	r.waitWithin(t, "kb gone", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.rootOf("kb") == "" && r.h.rootOf("ka") == next })
	})
	r.saidNoneOf(t, "no such workspace")
}

// TestADeletionWaitsForTheNames: Delete… of ka is confirmed when its rename to kb has been heard of and no
// listing has said what the names are now. The daemon refuses the old name, with nothing deleted: that is
// not the end of it. kb is deleted once the names are known, and not the one that may have taken ka.
func TestADeletionWaitsForTheNames(t *testing.T) {
	t.Parallel()
	for name, taken := range map[string]bool{"its name free": false, "its name another's": true} {
		t.Run(name, func(t *testing.T) { t.Parallel(); deletionWaits(t, taken) })
	}
}

func deletionWaits(t *testing.T, taken bool) {
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n"), "kd": fileDir(t, "d.md", "d\n")})
	sess := NewSession(d.sock, nil)
	var fails atomic.Bool
	var removed atomic.Int64
	sess.SetCallError(func(method string) error {
		if method == "workspace.list" && fails.Load() {
			return errors.New("not now")
		}
		return nil
	})
	sess.SetAfterCall(func(method string) {
		if method == "workspace.remove" {
			removed.Add(1)
		}
	})
	r := runTUI(t, sess, Options{Workspace: "kd"})
	r.waitWithin(t, "both listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.rootOf("ka") != "" && r.h.wsListing == 0 })
	})
	fails.Store(true)
	calls, next := [][]any{{"workspace.rename", "ka", "kb"}}, ""
	if taken {
		next = fileDir(t, "a.md", "next\n")
		calls = append(calls, []any{"workspace.add", "ka", next})
	}
	other := anotherClient(t, d.sock)
	for _, c := range calls {
		if _, err := other.Call(context.Background(), c[0].(string), c[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	r.waitWithin(t, "the rename heard of", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.wsUnsettled }) })
	onLoop(r, func() bool { r.h.startRemoveWorkspace(0); return true })
	r.s.WaitForText(t, "delete the workspace?")
	r.keys(t, key('y'))
	r.waitWithin(t, "the old name refused", daemonWait, func() bool {
		return removed.Load() == 1 && onLoop(r, func() bool { return len(r.h.wsWaits) > 0 })
	})
	fails.Store(false)
	r.waitNoticed(t, "deleted workspace kb")
	r.waitWithin(t, "kb gone", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.rootOf("kb") == "" && r.h.rootOf("ka") == next && !r.h.wsUnsettled })
	})
}

// TestSettingsRefusedAreSavedAgain: ka is renamed kb, another takes its name, and the window has not heard of
// it as the settings of ka are saved. Neither is changed: the dialog is back, with what was typed, and Save
// again saves kb's.
func TestSettingsRefusedAreSavedAgain(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n"), "kd": fileDir(t, "d.md", "d\n")})
	sess := gatedSession(d.sock)
	r := runTUI(t, sess.Session, Options{Workspace: "kd"})
	r.waitWithin(t, "both listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.rootOf("ka") != "" && r.h.wsListing == 0 })
	})
	r.h.p.Post(r.h.manageWorkspaces)
	r.s.WaitForText(t, "Advanced…")
	r.openSettings(t, "ka", 0)
	sess.hush(t)
	defer sess.hear()
	other := anotherClient(t, d.sock)
	for _, c := range [][]any{{"workspace.rename", "ka", "kb"}, {"workspace.add", "ka", fileDir(t, "a.md", "next\n")}} {
		if _, err := other.Call(context.Background(), c[0].(string), c[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	tokens := func(name string) int64 {
		return onLoop(r, func() int64 {
			for _, w := range r.h.workspaces.All() {
				if w.name == name {
					return w.sectionTokens
				}
			}
			return -1
		})
	}
	r.saveForm(func(f *settingsForm) { f.section = "777" })
	r.waitWithin(t, "refused, and the names listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return !r.h.wsUnsettled && r.h.wsListing == 0 }) && tokens("kb") > 0
	})
	if a, b := tokens("ka"), tokens("kb"); a == 777 || b == 777 {
		t.Errorf("refused, and ka has %d and kb %d", a, b)
	}
	r.s.WaitForText(t, "no such workspace")
	if got := onLoop(r, func() string { return r.h.settings.form().section }); got == "" {
		t.Error("the dialog is not back")
	}
	r.saveForm(func(f *settingsForm) { f.section = "777" })
	r.waitWithin(t, "saved", daemonWait, func() bool { return tokens("kb") == 777 })
	if a := tokens("ka"); a == 777 {
		t.Error("the other workspace's settings were saved over")
	}
}

// TestARenameToANameStillListed: this window renames ka to kb, and its list still has another as kb, which was
// renamed or removed since. Whose kb is, the next listing says: what is asked by either name before it is held
// for it, and what was asked before is void.
func TestARenameToANameStillListed(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n"), "kb": fileDir(t, "b.md", "b\n")})
	r := runTUI(t, NewSession(d.sock, nil), Options{Workspace: "ka"})
	r.waitWithin(t, "both listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.rootOf("kb") != "" && r.h.wsListing == 0 && !r.h.wsUnsettled })
	})
	type names struct {
		Before, After map[string]bool // void, by the name asked by
		Was           string          // the name ka is listed by
	}
	got := onLoop(r, func() names {
		before := map[string]wsHold{"ka": r.h.wsHeld("ka"), "kb": r.h.wsHeld("kb")}
		r.h.saved(before["ka"], map[string]any{"name": "kb"})
		n := names{Before: map[string]bool{}, After: map[string]bool{}}
		for ws, held := range before {
			n.Before[ws], n.After[ws] = held.void(), r.h.wsHeld(ws).void()
		}
		n.Was, _ = before["ka"].now()
		return n
	})
	all := map[string]bool{"ka": true, "kb": true}
	if want := (names{Before: all, After: all, Was: "ka"}); !reflect.DeepEqual(got, want) {
		t.Errorf("until the listing: %+v, want %+v", got, want)
	}
	r.waitWithin(t, "settled by the listing", daemonWait, func() bool {
		return onLoop(r, func() bool { return !r.h.wsUnsettled && r.h.wsListing == 0 && !r.h.wsHeld("ka").void() })
	})
}

// TestSettingsAreOfTheOneTheyWereOpenedFor: while the settings of ka are open, ka is renamed kb, and another
// may take its name. Saved, they are kb's, and the other's are as they were.
func TestSettingsAreOfTheOneTheyWereOpenedFor(t *testing.T) {
	t.Parallel()
	for name, taken := range map[string]bool{"its name free": false, "its name another's": true} {
		t.Run(name, func(t *testing.T) { t.Parallel(); settingsOfOne(t, taken) })
	}
}

func settingsOfOne(t *testing.T, taken bool) {
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n"), "kd": fileDir(t, "d.md", "d\n")})
	r := runTUI(t, NewSession(d.sock, nil), Options{Workspace: "kd"})
	r.waitWithin(t, "both listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.rootOf("ka") != "" && r.h.wsListing == 0 })
	})
	r.h.p.Post(r.h.manageWorkspaces)
	r.s.WaitForText(t, "Advanced…")
	r.openSettings(t, "ka", 0)
	other, next := anotherClient(t, d.sock), fileDir(t, "a.md", "next\n")
	calls := [][]any{{"workspace.rename", "ka", "kb"}, {"workspace.add", "ka", next}}
	if !taken {
		calls, next = calls[:1], ""
	}
	for _, c := range calls {
		if _, err := other.Call(context.Background(), c[0].(string), c[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	r.waitWithin(t, "the names listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.rootOf("kb") != "" && r.h.rootOf("ka") == next })
	})
	r.saveForm(func(f *settingsForm) { f.section = "777" })
	r.waitWithin(t, "saved", daemonWait, func() bool {
		return onLoop(r, func() bool {
			for _, w := range r.h.workspaces.All() {
				if w.name == "kb" && w.sectionTokens == 777 {
					return true
				}
			}
			return false
		})
	})
	if onLoop(r, func() bool {
		return slices.ContainsFunc(r.h.workspaces.All(), func(w wsInfo) bool { return w.name != "kb" && w.sectionTokens == 777 })
	}) {
		t.Error("another workspace's settings were saved over")
	}
}

// saidNoneOf fails with the notices that say text.
func (r *running) saidNoneOf(t *testing.T, text string) {
	t.Helper()
	if got := onLoop(r, func() (out []string) {
		for _, x := range r.h.noticeLog.Items {
			if strings.Contains(x.Text, text) {
				out = append(out, x.Text)
			}
		}
		return out
	}); len(got) != 0 {
		t.Errorf("told of a failure: %q", got)
	}
}

// TestARenameNotHeardOfYet: the workspace is renamed, and another is made by its name with files at the
// same paths, and the window has heard of neither. What is opened and saved then is its own workspace's:
// the daemon refuses the name by the UID, and the window lists the workspaces and asks again.
func TestARenameNotHeardOfYet(t *testing.T) {
	t.Parallel()
	mine, theirs := fileDir(t, "a.md", "mine a\n", "b.md", "mine b\n"), fileDir(t, "a.md", "theirs a\n", "b.md", "theirs b\n")
	d := startManaged(t, map[string]string{"ka": mine})
	sess := gatedSession(d.sock)
	r := runTUI(t, sess.Session, Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 && len(r.h.files.Paths) > 0 })
	})
	r.openWith(t, "ka", "a.md", "1")
	other := anotherClient(t, d.sock)
	made := func(calls ...[]any) {
		t.Helper()
		for _, c := range calls {
			if _, err := other.Call(context.Background(), c[0].(string), c[1:]...); err != nil {
				t.Fatal(err)
			}
		}
	}
	sess.hush(t)
	defer sess.hear()
	made([]any{"workspace.rename", "ka", "kb"}, []any{"workspace.add", "ka", theirs})
	onLoop(r, func() bool { r.h.save(); return true })
	r.waitWithin(t, "the save", daemonWait, func() bool {
		b, _ := os.ReadFile(filepath.Join(mine, "a.md"))
		return string(b) == "1mine a\n" && onLoop(r, func() bool { return r.h.file.ws == "kb" && !r.h.file.dirty })
	})
	r.waitWithin(t, "no listing on its way", daemonWait, func() bool { // it would tell of the names made next
		return onLoop(r, func() bool { return !r.h.wsUnsettled && r.h.wsListing == 0 })
	})
	sess.g.shut("workspace.list") // for whatever else asks: with the names known, kb is the other's
	made([]any{"workspace.remove", "ka"}, []any{"workspace.rename", "kb", "kc"}, []any{"workspace.add", "kb", theirs})
	onLoop(r, func() bool { core{r.h}.OpenRef("kb", "b.md"); return true })
	sess.g.open("workspace.list")
	r.waitWithin(t, "b.md", daemonWait, func() bool {
		return onLoop(r, func() bool {
			return r.h.file.open && r.h.file.path == "b.md" && r.h.file.ws == "kc" && r.h.core.Value() == "mine b\n"
		})
	})
	for p, want := range map[string]string{"a.md": "theirs a\n", "b.md": "theirs b\n"} {
		if b, _ := os.ReadFile(filepath.Join(theirs, p)); string(b) != want {
			t.Errorf("the other workspace's %s holds %q", p, b)
		}
	}
	r.saidNoneOf(t, "no such workspace")
}

// TestASaveThatWaitsGivesWayToTheNext: a save is refused by the old name and waits for the names, and the user
// types on and saves again. One write goes out once they are known, the newer, and no conflict is asked about.
// What the first was to go on with, a close say, the newer goes on with, once.
func TestASaveThatWaitsGivesWayToTheNext(t *testing.T) {
	t.Parallel()
	mine := fileDir(t, "a.md", "a\n")
	d := startManaged(t, map[string]string{"ka": mine})
	sess := NewSession(d.sock, nil)
	var fails atomic.Bool
	var wrote atomic.Int64
	sess.SetCallError(func(method string) error {
		if method == "workspace.list" && fails.Load() {
			return errors.New("not now")
		}
		return nil
	})
	sess.SetAfterCall(func(method string) {
		if method == "doc.write" {
			wrote.Add(1)
		}
	})
	r := runTUI(t, sess, Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 && len(r.h.files.Paths) > 0 })
	})
	r.openWith(t, "ka", "a.md", "1")
	fails.Store(true)
	if _, err := anotherClient(t, d.sock).Call(context.Background(), "workspace.rename", "ka", "kb"); err != nil {
		t.Fatal(err)
	}
	r.waitWithin(t, "the rename heard of", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.wsUnsettled }) })
	var then atomic.Int64
	for n := range int64(2) {
		onLoop(r, func() bool {
			_, _ = r.h.core.Insert(r.h.core.Cursor(), "2")
			if n > 0 {
				r.h.save()
				return true
			}
			r.h.writeAs(r.h.authorityNow(), r.h.active, r.h.core.Value(), r.h.file.version, func() { then.Add(1) })
			return true
		})
		r.waitWithin(t, "refused, and waiting", daemonWait, func() bool {
			return wrote.Load() == n+1 && onLoop(r, func() bool { return !r.h.active.saving })
		})
	}
	text := onLoop(r, func() string { return r.h.core.Value() })
	fails.Store(false)
	r.waitWithin(t, "saved", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.file.ws == "kb" && !r.h.file.dirty && !r.h.active.saving })
	})
	r.lists(t)
	if b, _ := os.ReadFile(filepath.Join(mine, "a.md")); string(b) != text {
		t.Errorf("on disk is %q, want the last text %q", b, text)
	}
	if n := wrote.Load(); n != 3 {
		t.Errorf("%d writes went out, want two refused and one more", n)
	}
	onLoop(r, func() bool { _, _ = r.h.core.Insert(r.h.core.Cursor(), "3"); r.h.save(); return true })
	r.waitWithin(t, "saved once more", daemonWait, func() bool {
		return wrote.Load() == 4 && onLoop(r, func() bool { return !r.h.file.dirty && !r.h.active.saving })
	})
	if n := then.Load(); n != 1 {
		t.Errorf("what the first save was to go on with ran %d times, want once", n)
	}
}

// TestRefusalsOutTogetherAreOne: many requests are out as the name moves, and each is refused. That is one
// refusal of the name, and all are asked again.
func TestRefusalsOutTogetherAreOne(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n")})
	r := runTUI(t, NewSession(d.sock, nil), Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 && !r.h.wsUnsettled })
	})
	refused := &golibrpc.Error{Code: rpc.CodeNoSuchWorkspace, Message: "no such workspace"}
	got := onLoop(r, func() (asked int) {
		var out []wsHold
		for range 3 * wsRefusals {
			out = append(out, r.h.wsHeld("ka"))
		}
		for _, held := range out {
			if held.heed(refused) {
				asked++
			}
		}
		return asked
	})
	if got != 3*wsRefusals {
		t.Errorf("%d of %d are asked again", got, 3*wsRefusals)
	}
}

// TestSettingsOfANewWorkspaceAreItsOwn: a workspace is added with settings, and before the window reads it back
// it is renamed by another client, and another takes its name. The settings are the added one's.
func TestSettingsOfANewWorkspaceAreItsOwn(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"kd": fileDir(t, "d.md", "d\n")})
	sess, other := NewSession(d.sock, nil), anotherClient(t, d.sock)
	mine, next := fileDir(t, "a.md", "a\n"), fileDir(t, "a.md", "next\n")
	sess.SetAfterCall(func(method string) {
		if method != "workspace.add" {
			return
		}
		for _, c := range [][]any{{"workspace.rename", "ka", "kb"}, {"workspace.add", "ka", next}} {
			if _, err := other.Call(context.Background(), c[0].(string), c[1:]...); err != nil {
				t.Error(err)
			}
		}
	})
	r := runTUI(t, sess, Options{Workspace: "kd"})
	r.waitWithin(t, "kd entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.wsListing == 0 })
	})
	r.h.p.Post(r.h.startAddWorkspace)
	r.s.WaitForText(t, "add a workspace")
	r.saveForm(func(f *settingsForm) { f.name, f.root, f.section = "ka", mine, "777" })
	tokens := func() map[string]int64 {
		return onLoop(r, func() map[string]int64 {
			out := map[string]int64{}
			for _, w := range r.h.workspaces.All() {
				out[w.name] = w.sectionTokens
			}
			return out
		})
	}
	r.waitWithin(t, "added, with its settings", daemonWait, func() bool { return tokens()["kb"] == 777 })
	if got := tokens(); got["ka"] == 777 || got["ka"] == 0 {
		t.Errorf("the settings are %v, want kb's alone changed", got)
	}
}

// TestAFilesListingIsWordOfARename: the workspace in use is renamed, the window has not heard of it, and asks
// for its files. The answer, that nobody has the name, is no failure to tell of: the name it has now is found.
func TestAFilesListingIsWordOfARename(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n")})
	sess := gatedSession(d.sock)
	r := runTUI(t, sess.Session, Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 && len(r.h.files.Paths) > 0 })
	})
	sess.hush(t)
	defer sess.hear()
	if _, err := anotherClient(t, d.sock).Call(context.Background(), "workspace.rename", "ka", "kb"); err != nil {
		t.Fatal(err)
	}
	onLoop(r, func() bool { r.h.setFiles(nil); r.h.listFiles(); return true })
	r.waitWithin(t, "kb's files", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.ws == "kb" && len(r.h.files.Paths) > 0 })
	})
	r.saidNoneOf(t, "no such workspace")
}

// TestAFailureByAMovedNameIsNotTold: a request of the page's fails, since nobody has the name of its workspace.
// The workspaces are listed: one was renamed, so nothing is said. With the names as they were it is told, each
// time after one listing. And that says nothing of a later one: when a name has moved since, it is not told.
func TestAFailureByAMovedNameIsNotTold(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n")})
	sess := gatedSession(d.sock)
	var listed atomic.Int64
	sess.SetAfterCall(func(method string) {
		if method == "workspace.list" {
			listed.Add(1)
		}
	})
	r := runTUI(t, sess.Session, Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 && !r.h.wsUnsettled })
	})
	sess.hush(t)
	defer sess.hear()
	refused := &golibrpc.Error{Code: rpc.CodeNoSuchWorkspace, Message: "no such workspace"}
	fail := func(what string) { onLoop(r, func() bool { core{r.h}.Failed(what, refused); return true }) }
	if _, err := anotherClient(t, d.sock).Call(context.Background(), "workspace.rename", "ka", "kb"); err != nil {
		t.Fatal(err)
	}
	fail("moved")
	r.waitWithin(t, "kb, and the names settled", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.ws == "kb" && !r.h.wsUnsettled && r.h.wsListing == 0 })
	})
	r.saidNoneOf(t, "no such workspace")
	fail("not moved")
	r.waitNoticed(t, "not moved: no such workspace")
	was := listed.Load()
	fail("again")
	r.waitNoticed(t, "again: no such workspace")
	if n := listed.Load(); n != was+1 {
		t.Errorf("listed %d times for one failure, want once", n-was)
	}
	if _, err := anotherClient(t, d.sock).Call(context.Background(), "workspace.rename", "kb", "kc"); err != nil {
		t.Fatal(err)
	}
	fail("moved since")
	r.waitWithin(t, "kc, and the names settled", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.ws == "kc" && !r.h.wsUnsettled && r.h.wsListing == 0 })
	})
	r.saidNoneOf(t, "moved since")
}

// TestARefusalThatStaysIsAFailure: the daemon refuses a workspace that it lists as it was, each time: the
// open is asked for again a few times, and then told as failed.
func TestARefusalThatStaysIsAFailure(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n")})
	sess := NewSession(d.sock, nil)
	var asked atomic.Int64
	sess.SetCallError(func(method string) error {
		if method != "doc.read" {
			return nil
		}
		asked.Add(1)
		return &golibrpc.Error{Code: rpc.CodeNoSuchWorkspace, Message: "no such workspace"}
	})
	r := runTUI(t, sess, Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 })
	})
	onLoop(r, func() bool { core{r.h}.OpenRef("ka", "a.md"); return true })
	r.waitWithin(t, "the failure", daemonWait, func() bool { return r.said("no such workspace") == 1 })
	if n := asked.Load(); n != wsRefusals+1 {
		t.Errorf("asked %d times, want %d", n, wsRefusals+1)
	}
}

// TestAWorkspaceWithNoUIDIsNotWrittenAgain: a daemon that gives no UIDs may have written a file by a name
// that moved to another workspace meanwhile. A write it refused is not sent again unasked: the page keeps
// its text, unsaved, and says so.
func TestAWorkspaceWithNoUIDIsNotWrittenAgain(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	g, out := &held{}, make(chan struct{}, 16)
	sess := NewSession(d.sock, nil)
	sess.SetAfterCall(func(method string) {
		if method == "doc.write" {
			out <- struct{}{}
			g.wait(method, nil)
		}
	})
	r := runTUI(t, sess, Options{})
	r.connected(t)
	r.waitWithin(t, "the notes listed", daemonWait, func() bool { return len(r.listed()) > 0 })
	r.openWith(t, "kb", "a.md", "1")
	if onLoop(r, func() bool { return r.h.uidOf("kb") != "" }) {
		t.Fatal("this daemon was to give no UID")
	}
	d.write(t, "kb", "a.md", "changed\n") // so that the write is refused
	g.shut("doc.write")
	onLoop(r, func() bool { r.h.save(); return true })
	select {
	case <-out:
	case <-time.After(daemonWait):
		t.Fatal("nothing was written")
	}
	onLoop(r, func() bool {
		r.h.applyEvents([]peerEvent{{seq: 1, kind: "workspace.removed", workspace: "kb", client: "another"}})
		return true
	})
	g.open("doc.write")
	r.waitNoticed(t, "a.md is not saved")
	if f := r.file(); !f.dirty || !f.open || r.editorText() != "1a\n" || len(out) != 0 {
		t.Errorf("after it: dirty %v, open %v, %q, sent again %d times", f.dirty, f.open, r.editorText(), len(out))
	}
}
