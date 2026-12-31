package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/derived"
	"github.com/yongjohnlee80/autodoc/core/registrations"
	serving "github.com/yongjohnlee80/autodoc/internal/daemon"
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
					r.h.saved("ka", map[string]any{"name": "ka2"})
				} else {
					r.h.applyEvents([]peerEvent{{seq: 1, kind: "workspace.renamed", workspace: "ka", client: "another", detail: "ka2"}})
				}
				return true
			})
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
// way back, while the workspace is renamed. It is asked again by the new name, with no failure told of.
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
				if c.verb == "doc.read" || !back { // a write that landed is not made again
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
// another workspace, with files at the same paths, has the name ka. That one answers it. Before the
// answer comes back it is gone, and kb is ka again. The name is the one that was asked by, and still
// the answer is not used: it is asked again, the page is of its own file, and the other's is as it was.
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
		t.Run(c.name, func(t *testing.T) {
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
			call("workspace.remove", "ka")
			call("workspace.rename", "kb", "ka")
			g.open("sys.events")
			r.waitWithin(t, "both renames heard of", daemonWait, func() bool {
				return onLoop(r, func() bool { return len(r.h.wsRenames) >= 2 && r.h.ws == "ka" })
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
// the name by then.
func TestANameLeadsToTheWorkspaceThatHadIt(t *testing.T) {
	r := runTUI(t, NewSession("unused", nil), Options{})
	onLoop(r, func() bool {
		h := r.h
		listed := func(names ...string) {
			var list []wsInfo
			for _, n := range names {
				list = append(list, wsInfo{name: n, root: "/" + n, state: "ready"})
			}
			h.workspaces.Reset(list)
		}
		check := func(what, got, want string) {
			if got != want {
				t.Errorf("%s: %q, want %q", what, got, want)
			}
		}
		early := h.wsHeld("a")
		h.workspaceRenamed("a", "b")
		middle := h.wsHeld("b")
		h.workspaceRenamed("b", "c")
		late := h.wsHeld("b")
		listed("c")
		check("a, renamed twice", h.wsNow("a"), "c")
		check("b, renamed once", h.wsNow("b"), "c")
		listed("c", "b")
		check("a, with another b", h.wsNow("a"), "c")
		check("b, another's by now", h.wsNow("b"), "b")
		h.workspaceRenamed("b", "d") // the other one
		listed("c", "d")
		check("a, with the other b renamed", h.wsNow("a"), "c")
		check("held from the start", early.now(), "c")
		check("held from between", middle.now(), "c")
		check("held on the other b", late.now(), "d")
		h.workspaceRenamed("c", "a")
		listed("a", "d")
		check("a, back again", h.wsNow("a"), "a")
		check("c, back to a", h.wsNow("c"), "a")
		check("held, and back again", early.now(), "a")
		since := h.wsHeld("a")
		taken, gone := h.wsHeld("e"), h.wsHeld("g")
		h.workspaceRenamed("d", "e")
		h.settleGone([]string{"g"})
		for what, c := range map[string]struct {
			w    wsHold
			want bool
		}{"held, and back again": {early, true}, "held on the other b": {late, true}, "held since": {since, false}, "held, its name another's since": {taken, true}, "held, and gone": {gone, true}} {
			if c.w.renamed() != c.want {
				t.Errorf("%s: renamed is %v", what, !c.want)
			}
		}
		check("z, never renamed", h.wsNow("z"), "z")
		check("no workspace", h.wsHeld("").now(), "")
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
// event log heard first, or a listing; the window in either of the two, or in a third. Files of both are
// open, one of each unsaved. kb's stay open under the name ka and are saved there; ka's are ka's no more,
// the clean one closed and the unsaved one a draft, so nothing typed for the one is written to the other.
// The window is in a workspace there is, and hears what other clients do next.
func TestANameTakenFromOneRemoved(t *testing.T) {
	for _, own := range []bool{false, true} {
		for _, listed := range []bool{false, true} {
			for _, in := range []string{"ka", "kb", "kd"} {
				name := map[bool]string{false: "by another client", true: "by this window"}[own] + ", " + map[bool]string{false: "events", true: "a listing"}[listed] + " first, in " + in
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					mine := fileDir(t, "a.md", "mine a\n", "b.md", "mine b\n", "mine.md", "m\n")
					theirs := fileDir(t, "a.md", "theirs a\n", "b.md", "theirs b\n", "theirs.md", "t\n")
					d := startManaged(t, map[string]string{"ka": theirs, "kb": mine, "kd": fileDir(t, "d.md", "d\n")})
					sess := gatedSession(d.sock)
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
					sess.hush(t)
					if _, err := other.Call(context.Background(), "workspace.remove", "ka"); err != nil {
						t.Fatal(err)
					}
					by := other
					if own {
						by = sess.Session
					}
					if _, err := by.Call(context.Background(), "workspace.rename", "kb", "ka"); err != nil {
						t.Fatal(err)
					}
					if listed {
						r.lists(t)
					}
					if own {
						onLoop(r, func() bool { r.h.saved("kb", map[string]any{"name": "ka"}); return true })
					}
					sess.hear()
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
						return onLoop(r, func() bool { return r.h.rootOf("kc") == mine && r.h.wsHeldList == nil && r.h.wsListing == 0 })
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
// new one's.
func TestANameGivenToANewOne(t *testing.T) {
	for _, listed := range []bool{false, true} {
		for _, in := range []string{"ka", "kd"} {
			t.Run(map[bool]string{false: "events", true: "a listing"}[listed]+" first, in "+in, func(t *testing.T) {
				t.Parallel()
				next := fileDir(t, "a.md", "new a\n", "b.md", "new b\n", "new.md", "n\n")
				d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "a\n", "b.md", "b\n"), "kd": fileDir(t, "d.md", "d\n")})
				sess := gatedSession(d.sock)
				r := runTUI(t, sess.Session, Options{Workspace: "ka"})
				r.waitWithin(t, "both listed", daemonWait, func() bool {
					return onLoop(r, func() bool {
						return r.h.entered && r.h.rootOf("ka") != "" && r.h.rootOf("kd") != "" && r.h.wsListing == 0
					})
				})
				r.openWith(t, "ka", "a.md", "")
				r.openWith(t, "ka", "b.md", "0")
				want := []string{"draft 0b\n"}
				if in == "kd" {
					r.openWith(t, "kd", "d.md", "")
					want = append(want, "kd:d.md d\n")
				}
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
				if got := r.opened(); !slices.Equal(got, want) {
					t.Errorf("open are %q, want %q", got, want)
				}
			})
		}
	}
}

// TestAListingAheadOfTheRename: another client renames the workspace in use, and a listing says so before
// the event log does. The file open in it, unsaved, waits for the rename and follows it, and is no draft.
// With events missed, no rename will be heard, and the listing is taken at its word.
func TestAListingAheadOfTheRename(t *testing.T) {
	t.Parallel()
	root := fileDir(t, "a.md", "a\n")
	d := startManaged(t, map[string]string{"ka": root})
	g := &held{}
	sess := NewSession(d.sock, nil)
	sess.SetBeforeCall(g.wait)
	r := runTUI(t, sess, Options{Workspace: "ka"})
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && r.h.ws == "ka" && r.h.wsListing == 0 && len(r.h.files.Paths) > 0 })
	})
	onLoop(r, func() bool { core{r.h}.OpenRef("ka", "a.md"); return true })
	r.waitFile(t, "a.md")
	onLoop(r, func() bool { _, _ = r.h.core.Insert(r.h.core.Cursor(), "1"); return true })
	other := anotherClient(t, d.sock)
	rename := func(from, to string, missed bool) {
		t.Helper()
		g.shut("sys.events")
		if _, err := other.Call(context.Background(), "workspace.rename", from, to); err != nil {
			t.Fatal(err)
		}
		onLoop(r, func() bool { r.h.evMissed = missed; r.h.loadWorkspaces(); return true })
		r.waitWithin(t, "listed", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.wsListing == 0 }) })
	}
	at := func() string {
		return onLoop(r, func() string { return fmt.Sprint(r.h.ws, " ", r.h.file.open, " ", r.h.file.dirty) })
	}
	rename("ka", "kb", false)
	if got := at(); got != "ka true true" && got != "kb true true" { // a poll may have been out already
		t.Errorf("listed ahead of the rename: %s", got)
	}
	g.open("sys.events")
	r.waitWithin(t, "the rename", daemonWait, func() bool { return at() == "kb true true" })
	stillSaves(t, r, root, "a.md")
	rename("kb", "kc", true)
	r.waitWithin(t, "the listing's word", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.ws == "kc" }) })
	g.open("sys.events")
}

// TestARenameNothingTellsOf: this window's own connection renames the workspace in use with no answer
// that says so, as a script's call does: the log leaves it out as this window's own. The listing waits for
// the log, once, and is then taken as it is.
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
	r.lists(t)
	r.waitWithin(t, "kb", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.ws == "kb" && r.h.entered && r.h.rootOf("ka") == "" && r.h.wsHeldList == nil })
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
