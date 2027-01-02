package tui

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/autodoc/tui/relations"
)

// graphView is a relation view as the tests of its groups drive it, a terminal's or a window's
// (graphroots_gui_test.go).
type graphView struct {
	Toggle, OpenSettings func()
	Snapshot             func() relations.ViewState
	EditGroups           func() *relations.GroupEditor
}

// cellGraphView is f as a graphView, when it is a terminal's GlobeMap or Mindmap.
func cellGraphView(f feature.Feature) (graphView, bool) {
	v, ok := f.(interface {
		Toggle()
		OpenSettings()
		Snapshot() relations.ViewState
		EditGroups() *relations.GroupEditor
	})
	if !ok {
		return graphView{}, false
	}
	return graphView{v.Toggle, v.OpenSettings, v.Snapshot, v.EditGroups}, true
}

// graphViewOf is r's view of that name ("globemap", "mindmap"), made a graphView by as.
func graphViewOf(t *testing.T, r *running, name string, as func(feature.Feature) (graphView, bool)) graphView {
	t.Helper()
	var v graphView
	if !onLoop(r, func() bool {
		for _, f := range r.h.reg.Features {
			if g, ok := as(f); ok && f.Name() == name {
				v = g
				return true
			}
		}
		return false
	}) {
		t.Fatalf("the program has no %s", name)
	}
	return v
}

// listsGroup reports whether v holds and lists kb's groups, read, the first in colour, n of them.
func (v graphView) listsGroup(r *running, n int, colour uint32) func() bool {
	return func() bool {
		return onLoop(r, func() bool {
			s, c := v.Snapshot(), relations.HexColour(colour)
			return len(s.Groups) == n && s.Groups[0].Colour == c &&
				s.Editor.Workspace == "kb" && !s.Editor.Loading && len(s.Editor.Groups) == n && s.Editor.Groups[0].Colour == c
		})
	}
}

// movedKB removes the workspace kb and adds it again at root, as another client does, and waits
// until it is the one in use there. between is the workspace entered meanwhile, "" when there is none.
func movedKB(t *testing.T, r *running, root, between string) {
	t.Helper()
	r.h.p.Post(func() { r.h.removeWorkspaceConfirmed("kb") })
	r.waitWithin(t, "kb gone", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.ws == between && r.h.rootOf("kb") == "" })
	})
	if _, err := (core{r.h}).Call(context.Background(), "workspace.add", "kb", root); err != nil {
		t.Fatal(err)
	}
	r.waitWithin(t, "kb in use at its new root", daemonWait, func() bool {
		return onLoop(r, func() bool {
			switch {
			case r.h.rootOf("kb") != root:
				if r.h.wsListing == 0 {
					r.h.loadWorkspaces()
				}
			case r.h.ws != "kb":
				_ = (core{r.h}).UseWorkspace("kb") // refused until it is ready
				if r.h.ws != "kb" && r.h.wsListing == 0 {
					r.h.loadWorkspaces()
				}
			default:
				return true
			}
			return false
		})
	})
	r.waitListed(t, 2)
}

// graphGroup is one group of view's in a graph file.
func graphGroup(view, query, colour string) string {
	return "[[" + view + ".groups]]\nquery = \"" + query + "\"\ncolour = \"" + colour + "\"\n"
}

func graphFileOf(root string) string {
	b, _ := os.ReadFile(relations.GraphFile(root))
	return string(b)
}

// TestAViewsGroupsAreItsWorkspacesRoots: viewsGroupsFollowTheRoot, in a terminal.
func TestAViewsGroupsAreItsWorkspacesRoots(t *testing.T) {
	viewsGroupsFollowTheRoot(t, false, cellGraphView)
}

// TestAGraphFileThatDoesNotReadIsLeftAsItIs: unreadFilesAreKept, in a terminal.
func TestAGraphFileThatDoesNotReadIsLeftAsItIs(t *testing.T) {
	unreadFilesAreKept(t, false, cellGraphView)
}

// unreadFilesAreKept: a graph file with a mistake in it stays byte for byte as it is, in the GlobeMap and
// in the Mindmap: as the view opens and makes groups to show, and at every way to edit them, which the
// settings refuse and say why. Once it is mended, its groups are listed as the settings open, and take
// an edit. The mutant, named here: a file that doesn't parse is taken for one without groups.
func unreadFilesAreKept(t *testing.T, window bool, as func(feature.Feature) (graphView, bool)) {
	for _, view := range []string{"globemap", "mindmap"} {
		t.Run(view, func(t *testing.T) {
			good := "# mine, by hand\n" + graphGroup(view, "path:notes/", "#edc948") + graphGroup(view, "tag:#mine", "#e15759")
			bad := strings.Replace(good, `"tag:#mine"`, `"tag:#mine`, 1)
			kb := groupsKB(t, bad)
			d := startManaged(t, map[string]string{"kb": kb})
			r := runTUISized(t, NewSession(d.sock, nil), Options{GUI: window}, 120, 36)
			r.waitAttached(t, "kb")
			r.waitListed(t, 2)
			v := graphViewOf(t, r, view, as)
			onLoop(r, func() bool { r.h.openPath("a.md"); return true })
			r.waitFile(t, "a.md")
			onLoop(r, func() bool { v.Toggle(); return true })
			r.waitWithin(t, "groups made in its place", daemonWait, func() bool {
				return onLoop(r, func() bool { s := v.Snapshot(); return s.Open && len(s.Groups) > 0 })
			})
			onLoop(r, func() bool { v.OpenSettings(); return true })
			name := map[string]string{"globemap": "App.globeGroupsNote", "mindmap": "App.mindGroupsNote"}[view]
			note := func() string {
				return onLoop(r, func() string { v, _ := r.h.p.Tree().Source(name); return v.Raw })
			}
			says := func() bool { return strings.Contains(note(), "graph.toml can't be read") }
			r.waitWithin(t, "the settings say that it can't be read", daemonWait, says)
			before := onLoop(r, func() []relations.Group { return v.Snapshot().Editor.Groups })
			onLoop(r, func() bool {
				e := v.EditGroups()
				e.SetColour("#123456")
				e.SetQuery("tag:#other")
				e.Add()
				e.AddMissing()
				return true
			})
			if got := onLoop(r, func() []relations.Group { return v.Snapshot().Editor.Groups }); !slices.Equal(got, before) || !says() {
				t.Errorf("an edit was taken: %v, where there were %v; the note: %q", got, before, note())
			}
			// a write would be under way by now: the settings opened again read the file after it
			onLoop(r, func() bool { v.OpenSettings(); return true })
			r.waitWithin(t, "read again, and said again", daemonWait, says)
			if f := graphFileOf(kb); f != bad {
				t.Fatalf("the graph file with a mistake in it was written over:\n%s", f)
			}

			if err := os.WriteFile(relations.GraphFile(kb), []byte(good), 0o600); err != nil {
				t.Fatal(err)
			}
			onLoop(r, func() bool { v.OpenSettings(); return true })
			r.waitWithin(t, "its own groups, once it is mended", daemonWait, v.listsGroup(r, 2, 0xedc948))
			onLoop(r, func() bool { v.EditGroups().SetColour("#123456"); return true })
			r.waitWithin(t, "an edit written again", daemonWait, func() bool {
				f := graphFileOf(kb)
				return strings.Contains(f, `colour = "#123456"`) && strings.Contains(f, `"tag:#mine"`)
			})
		})
	}
}

// viewsGroupsFollowTheRoot: a workspace removed and added again under its name at another root has
// the groups of that root's graph file, in the GlobeMap and in the Mindmap: the view's as it opens,
// listed in its settings, and an edit there changes them alone. What the old root had is never
// written over the new root's. The name comes back in two ways: with nothing entered in between (it
// was the only workspace), and with another workspace entered while the view was closed.
// The mutant, named here: a view knows its groups' workspace by its name alone.
func viewsGroupsFollowTheRoot(t *testing.T, window bool, as func(feature.Feature) (graphView, bool)) {
	for _, view := range []string{"globemap", "mindmap"} {
		for _, between := range []string{"", "other"} {
			name := view + ", the only workspace"
			if between != "" {
				name = view + ", another entered in between"
			}
			t.Run(name, func(t *testing.T) {
				old := groupsKB(t, graphGroup(view, "path:notes/", "#edc948")+graphGroup(view, "tag:#old", "#e15759"))
				moved := groupsKB(t, graphGroup(view, "path:notes/", "#4e79a7"))
				was := graphFileOf(old)
				roots := map[string]string{"kb": old}
				if between != "" {
					roots[between] = fileDir(t, "o.md", "# Other\n")
				}
				d := startManaged(t, roots)
				r := runTUISized(t, NewSession(d.sock, nil), Options{GUI: window}, 120, 36)
				r.waitAttached(t, "kb") // the first ready one, by name
				r.waitListed(t, 2)
				v := graphViewOf(t, r, view, as)
				open := func() {
					t.Helper()
					onLoop(r, func() bool { r.h.openPath("a.md"); return true }) // the Mindmap's root
					r.waitFile(t, "a.md")
					onLoop(r, func() bool { v.Toggle(); return true })
				}
				open()
				r.waitWithin(t, "the old root's groups", daemonWait, v.listsGroup(r, 2, 0xedc948))
				onLoop(r, func() bool { v.Toggle(); return true })

				movedKB(t, r, moved, between)
				open()
				r.waitWithin(t, "the new root's groups", daemonWait, v.listsGroup(r, 1, 0x4e79a7))
				onLoop(r, func() bool { v.OpenSettings(); v.EditGroups().SetColour("#123456"); return true })
				r.waitWithin(t, "the edit written to the new root", daemonWait, func() bool {
					return strings.Contains(graphFileOf(moved), `colour = "#123456"`)
				})
				if f := graphFileOf(moved); strings.Contains(f, "tag:#old") {
					t.Errorf("the old root's groups were written into the new root's graph file:\n%s", f)
				}
				if f := graphFileOf(old); f != was {
					t.Errorf("the old root's graph file changed:\n%s", f)
				}
			})
		}
	}
}

// TestAnEditOfAnotherRootsGroupsIsNotSaved: the Mindmap's settings hold kb's groups as kb is removed
// and added again at another root. An edit of them is written to neither graph file: the groups of
// the new root are read and listed in their place, and the next edit is theirs.
func TestAnEditOfAnotherRootsGroupsIsNotSaved(t *testing.T) {
	old := groupsKB(t, graphGroup("mindmap", "path:notes/", "#edc948")+graphGroup("mindmap", "tag:#old", "#e15759"))
	moved := groupsKB(t, graphGroup("mindmap", "path:notes/", "#4e79a7"))
	d := startManaged(t, map[string]string{"kb": old})
	r := runTUISized(t, NewSession(d.sock, nil), Options{}, 120, 36)
	r.waitAttached(t, "kb")
	r.waitListed(t, 2)
	m := graphViewOf(t, r, "mindmap", cellGraphView)
	onLoop(r, func() bool { m.OpenSettings(); return true })
	r.waitWithin(t, "the old root's groups listed", daemonWait, m.listsGroup(r, 2, 0xedc948))
	wasOld, wasNew := graphFileOf(old), graphFileOf(moved)
	movedKB(t, r, moved, "")
	onLoop(r, func() bool { m.EditGroups().SetColour("#123456"); return true })
	r.waitWithin(t, "the new root's groups listed in their place", daemonWait, m.listsGroup(r, 1, 0x4e79a7))
	onLoop(r, func() bool { m.EditGroups().SetColour("#654321"); return true })
	r.waitWithin(t, "the next edit written", daemonWait, func() bool {
		return strings.Contains(graphFileOf(moved), `colour = "#654321"`)
	})
	if f := graphFileOf(moved); strings.Contains(f, "#123456") || strings.Contains(f, "tag:#old") {
		t.Errorf("the edit of the old root's groups reached the new root's graph file, which was\n%s\nand is\n%s", wasNew, f)
	}
	if f := graphFileOf(old); f != wasOld {
		t.Errorf("the old root's graph file changed:\n%s", f)
	}
}

// TestAWorkspaceLeftAndEnteredAgainKeepsItsGroupsEditable: the GlobeMap closed, another workspace
// entered and the first one again, the map opened: its groups take an edit, without its settings
// opened first. The mutant, named here: a map whose groups are its workspace's already doesn't read
// them, and the editor, unbound as the other was entered, refuses every edit from then on.
func TestAWorkspaceLeftAndEnteredAgainKeepsItsGroupsEditable(t *testing.T) {
	kb := groupsKB(t, graphGroup("globemap", "path:notes/", "#edc948"))
	d := startManaged(t, map[string]string{"kb": kb, "other": fileDir(t, "o.md", "# Other\n")})
	r := runTUISized(t, NewSession(d.sock, nil), Options{}, 120, 36)
	r.waitAttached(t, "kb") // the first ready one, by name
	enter := func(ws string) {
		t.Helper()
		r.h.p.Post(func() { r.h.enter(ws) })
		r.waitAttached(t, ws)
	}
	g := graphViewOf(t, r, "globemap", cellGraphView)
	onLoop(r, func() bool { g.Toggle(); return true })
	r.waitWithin(t, "kb's groups", daemonWait, g.listsGroup(r, 1, 0xedc948))
	onLoop(r, func() bool { g.Toggle(); return true })
	enter("other")
	enter("kb")
	onLoop(r, func() bool { g.Toggle(); return true })
	r.waitWithin(t, "kb's groups again, open to an edit", daemonWait, g.listsGroup(r, 1, 0xedc948))
	onLoop(r, func() bool { g.EditGroups().SetColour("#123456"); return true })
	r.waitWithin(t, "the edit written", daemonWait, func() bool { return strings.Contains(graphFileOf(kb), `colour = "#123456"`) })
}

// TestFirstGroupsGoIntoTheFileThatWasRead: kb's first groups are asked for, and kb is removed and added
// again at another root while its graph file is read. The groups made of the old root's folders go
// into the old root's file, and the new root's stays as it is. The mutant, named here: the store looks
// the file up by the workspace's name again as it saves.
func TestFirstGroupsGoIntoTheFileThatWasRead(t *testing.T) {
	old := groupsKB(t, "")
	moved := groupsKB(t, graphGroup("mindmap", "path:notes/", "#4e79a7"))
	d := startManaged(t, map[string]string{"kb": old})
	r := runTUISized(t, NewSession(d.sock, nil), Options{}, 120, 36)
	r.waitAttached(t, "kb")
	r.waitListed(t, 2)
	wasNew := graphFileOf(moved)
	open, done := make(chan struct{}), make(chan struct{})
	onLoop(r, func() bool {
		store := relations.NewGraphStore(core{r.h}, gatedFiles{core{r.h}, open}, "") // read only once open closes
		store.Groups("kb", relations.ViewMindmap, nil, relations.HexColour(0xffffff), func([]relations.Group) { close(done) })
		return true
	})
	movedKB(t, r, moved, "")
	close(open)
	select {
	case <-done:
	case <-time.After(daemonWait):
		t.Fatal("the first groups never came")
	}
	r.waitWithin(t, "the old root's file written", daemonWait, func() bool { return strings.Contains(graphFileOf(old), "path:notes/") })
	if f := graphFileOf(moved); f != wasNew {
		t.Errorf("the new root's graph file was written over:\n%s", f)
	}
}

// TestAnEditWhileTheWorkspaceIsNotListedLeavesItsGroups: an edit while kb isn't among the workspaces
// listed is not taken, and its groups stay in the settings, to be edited once it is listed again.
func TestAnEditWhileTheWorkspaceIsNotListedLeavesItsGroups(t *testing.T) {
	kb := groupsKB(t, graphGroup("globemap", "path:notes/", "#edc948"))
	d := startManaged(t, map[string]string{"kb": kb})
	r := runTUISized(t, NewSession(d.sock, nil), Options{}, 120, 36)
	r.waitAttached(t, "kb")
	r.waitListed(t, 2)
	g := graphViewOf(t, r, "globemap", cellGraphView)
	onLoop(r, func() bool { g.OpenSettings(); return true })
	r.waitWithin(t, "kb's groups listed", daemonWait, g.listsGroup(r, 1, 0xedc948))
	// in one turn of the loop: no listing comes in between
	if !onLoop(r, func() bool {
		list := slices.Clone(r.h.workspaces.All())
		r.h.workspaces.Reset(nil)
		g.EditGroups().SetColour("#123456")
		r.h.workspaces.Reset(list)
		e := g.Snapshot().Editor
		return !e.Loading && len(e.Groups) == 1 && e.Groups[0].Colour == relations.HexColour(0xedc948)
	}) {
		t.Fatal("an edit while kb wasn't listed changed or cleared its groups")
	}
	onLoop(r, func() bool { g.EditGroups().SetColour("#654321"); return true })
	r.waitWithin(t, "the edit written once it is listed", daemonWait, func() bool {
		return strings.Contains(graphFileOf(kb), `colour = "#654321"`)
	})
}
