package explorer

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/kind"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// guideFile is a guide with headings at three levels (tui's outline cells hold the same page).
const guideFile = "# Guide\n\nintro\n\n## Setup\n\nsteps\n\n### Linux\n\napt\n\n## Usage\n\nrun\n"

// at is where line (0-based) of text starts, plus col bytes: the cursor as Moved hands it.
func at(text string, line, col int) int {
	off := 0
	for range line {
		off += strings.IndexByte(text[off:], '\n') + 1
	}
	return off + col
}

// The outline, a feature of its own: the breadcrumb follows the page and its cursor, from where
// the cursor was when the page was shown; a page read again keeps the cursor Moved last put; plain
// text has none, YAML its key path; nothing is left once the page goes.
func TestTheOutlineFollowsThePageAndItsCursor(t *testing.T) {
	c := newScripted("kb")
	o := NewOutline(c)
	guide := feature.Page{Ref: feature.FileRef{WS: "kb", Path: "guide.md"}, Kind: kind.Markdown, Text: []byte(guideFile), Line: 10, At: at(guideFile, 10, 0)}
	crumbs := func(want ...string) {
		t.Helper()
		if !slices.Equal(c.LastCrumbs, want) {
			t.Fatalf("crumbs %q, want %q", c.LastCrumbs, want)
		}
	}
	o.Shown(guide) // the cursor on "apt", under Linux
	crumbs("Guide", "Setup", "Linux")
	o.Moved(14, at(guideFile, 14, 1)) // "run", under Usage
	crumbs("Guide", "Usage")
	o.Reread(guide) // the snapshot shown, its cursor still on "apt": the cursor stays where it moved
	crumbs("Guide", "Usage")

	o.Closed()
	crumbs()
	if o.Doc != nil {
		t.Fatal("the outline outlived its page")
	}
	o.Shown(feature.Page{Ref: feature.FileRef{WS: "kb", Path: "notes.txt"}, Kind: kind.Text, Text: []byte("# not a heading\n")})
	crumbs()
	// a file outside every workspace, whose path is the OS's own: its name, not its path
	o.Shown(feature.Page{Ref: feature.FileRef{Path: filepath.Join(t.TempDir(), "main.go")}, Kind: kind.Registered, Text: []byte("package main\n")})
	crumbs("main")
	conf := "server:\n  database:\n    host: db\n"
	o.Shown(feature.Page{Ref: feature.FileRef{WS: "kb", Path: "conf.yaml"}, Kind: kind.YAML, Text: []byte(conf), Line: 2, At: at(conf, 2, 6)})
	crumbs("server", "database", "host")
}

// Go › Outline lists the headings of the page as it is now and jumps to the one chosen; a page
// without headings says what its breadcrumb shows instead.
func TestTheOutlinePickerOpensAndJumps(t *testing.T) {
	c := newScripted("kb")
	o := NewOutline(c)
	c.CurrentPage = feature.Page{Ref: feature.FileRef{WS: "kb", Path: "conf.yaml"}, Kind: kind.YAML, Text: []byte("a: 1\n")}
	o.Open()
	if len(c.Opened) != 0 || len(c.Notes) != 1 || !strings.Contains(c.Notes[0], "conf.yaml has no headings to navigate: the breadcrumb shows its key path") {
		t.Fatalf("a YAML page's outline: opened %v, said %q", c.Opened, c.Notes)
	}
	c.CurrentPage = feature.Page{Ref: feature.FileRef{WS: "kb", Path: "guide.md"}, Kind: kind.Markdown, Text: []byte(guideFile)}
	o.Open()
	if !slices.Equal(c.Opened, []string{"outlinePicker"}) || len(o.pick.All) != 4 {
		t.Fatalf("opened %v over %d headings, want the picker over 4", c.Opened, len(o.pick.All))
	}
	o.jump(o.pick.All[3]) // Usage, line 13
	if !slices.Equal(c.Views, []string{"editor.line 12"}) {
		t.Fatalf("the jump moved the editor by %v", c.Views)
	}
	if !slices.Equal(c.LastCrumbs, []string{"Guide", "Usage"}) {
		t.Fatalf("crumbs after the jump %q", c.LastCrumbs)
	}
}
