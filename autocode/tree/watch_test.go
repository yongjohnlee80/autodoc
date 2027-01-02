package tree

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/yongjohnlee80/golib/vfs"
)

// TestAFolderIsToldOfItsOwnChanges: in a project watched whole, and in one watched folder by folder, each
// folder hears of what comes and goes in it. In the first it hears of nothing beside or beneath it; a
// watch of the system's own may say more (macOS tells of a new folder again as something is made in it),
// and the folder is read once for nothing. One whose watch ended hears nothing, the others go on; the
// project's end is the end of all.
func TestAFolderIsToldOfItsOwnChanges(t *testing.T) {
	for _, whole := range []bool{false, true} {
		t.Run(map[bool]string{false: "folder by folder", true: "whole"}[whole], func(t *testing.T) {
			if whole && runtime.GOOS == "darwin" {
				t.Skip("a build without cgo has no watch of a whole project there")
			}
			root := real(t)
			mk(t, root, "a/in/", "b/", ".git/")
			w := newWatcher(root, whole)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			told, over := map[string]chan bool{}, map[string]*watch{}
			for _, rel := range []string{".", "a", "a/in", "b"} {
				s := w.folder(ctx, filepath.Join(root, filepath.FromSlash(rel)))
				if s == nil {
					t.Fatalf("%s is not watched", rel)
				}
				c := make(chan bool, 16)
				told[rel], over[rel] = c, s
				go func() {
					for s.wait() {
						c <- true
					}
					close(c)
				}()
			}
			if whole != (len(w.subs) == 4) {
				t.Errorf("watched whole %v, %d folders are told from the project's watch", whole, len(w.subs))
			}
			hears := func(what string, want ...string) {
				t.Helper()
				for _, rel := range want {
					select {
					case _, ok := <-told[rel]:
						if !ok {
							t.Fatalf("%s: the watch of %s is over", what, rel)
						}
					case <-time.After(30 * time.Second):
						t.Fatalf("%s: %s heard nothing", what, rel)
					}
				}
				time.Sleep(2 * settle)
				for rel, c := range told {
					for len(c) != 0 {
						if <-c; whole {
							t.Errorf("%s: %s heard of it too", what, rel)
						}
					}
				}
			}
			mk(t, root, "a/new")
			hears("a file in a", "a")
			mk(t, root, "a/in/deep")
			hears("a file in a/in", "a/in")
			mk(t, root, ".git/index")
			hears("a file in .git")
			if err := os.Remove(filepath.Join(root, "a", "new")); err != nil {
				t.Fatal(err)
			}
			hears("the file in a gone", "a")
			over["a"].end()
			over["a"].end() // twice is once
			if _, ok := <-told["a"]; ok {
				t.Error("a, its watch ended, heard something")
			}
			delete(told, "a")
			mk(t, root, "a/again", "b/new")
			hears("files in a, not watched now, and in b", "b")
			if !whole { // a folder's own watch is ended by who has it; the project's ends every folder's
				for _, s := range over {
					s.end()
				}
			}
			w.end()
			for rel, c := range told {
				select {
				case _, ok := <-c:
					if ok {
						t.Errorf("%s heard something at the end", rel)
					}
				case <-time.After(30 * time.Second):
					t.Errorf("the watch of %s never ended", rel)
				}
			}
			if s := w.folder(ctx, root); whole && s != nil && s.fsys == nil {
				t.Error("a project that is over is watched whole again")
			} else {
				s.end()
			}
		})
	}
}

// TestAFileMadeRightAfterAWrite: told from the project's watch, a folder that hasn't looked yet hears of the file that
// came, whatever was written before it.
func TestAFileMadeRightAfterAWrite(t *testing.T) {
	w := newWatcher(t.TempDir(), true)
	events := make(chan vfs.Event)
	w.one = &watch{driver: events, cancel: func() {}}
	sub := &watch{events: make(chan vfs.Event, 1)}
	sub.cancel = func() { w.drop(sub) }
	w.subs[sub] = "sub"
	go w.pass(w.one)
	for _, e := range []vfs.Event{{Op: vfs.OpWrite, Path: "sub/in"}, {Op: vfs.OpCreate, Path: "sub/made"}, {Op: vfs.OpWrite, Path: "sub/made"}} {
		events <- e
	}
	told := make(chan bool, 1)
	go func() { told <- sub.wait() }()
	select {
	case ok := <-told:
		if !ok {
			t.Error("the folder's watch is over")
		}
	case <-time.After(10 * time.Second):
		t.Error("the folder wasn't told of the file")
	}
	close(events)
}
