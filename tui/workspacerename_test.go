package tui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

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

// TestARenamedWorkspacesOldNameMayBeAnothers: a name is followed only while no workspace has it, by
// as many renames as there were, and back again.
func TestARenamedWorkspacesOldNameMayBeAnothers(t *testing.T) {
	h := newHost(NewSession("unused", nil), Options{})
	listed := func(names ...string) {
		var list []wsInfo
		for _, n := range names {
			list = append(list, wsInfo{name: n, root: "/" + n, state: "ready"})
		}
		h.workspaces.Reset(list)
	}
	h.wsNames = map[string]string{"a": "b", "b": "c"}
	listed("c")
	if got := h.wsNow("a"); got != "c" {
		t.Errorf("a, renamed twice, is %q now, want c", got)
	}
	listed("c", "a")
	if got := h.wsNow("a"); got != "a" {
		t.Errorf("a, another workspace's name by now, is read as %q", got)
	}
	h.wsNames = map[string]string{"a": "b", "b": "a"} // never so (workspaceRenamed), and no loop if it were
	listed()
	_ = h.wsNow("a")
	if got := h.wsNow("z"); got != "z" {
		t.Errorf("z, never renamed, is %q", got)
	}
}
