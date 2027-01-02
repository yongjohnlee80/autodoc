//go:build gui

package tui

import (
	"testing"

	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/autodoc/tui/relations"
)

// windowGraphView is f as a graphView, when it is a window's GlobeMap or Mindmap.
func windowGraphView(f feature.Feature) (graphView, bool) {
	switch v := f.(type) {
	case *relations.GlobeMap:
		return graphView{v.Toggle, v.OpenSettings, func() relations.ViewState { return v.Snapshot().ViewState }, v.EditGroups}, true
	case *relations.Mindmap:
		return graphView{v.Toggle, v.OpenSettings, v.Snapshot, v.EditGroups}, true
	}
	return graphView{}, false
}

// TestAWindowViewsGroupsAreItsWorkspacesRoots: viewsGroupsFollowTheRoot, in a window.
func TestAWindowViewsGroupsAreItsWorkspacesRoots(t *testing.T) {
	viewsGroupsFollowTheRoot(t, true, windowGraphView)
}

// TestAWindowLeavesAGraphFileThatDoesNotReadAsItIs: unreadFilesAreKept, in a window.
func TestAWindowLeavesAGraphFileThatDoesNotReadAsItIs(t *testing.T) {
	unreadFilesAreKept(t, true, windowGraphView)
}
