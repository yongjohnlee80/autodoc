package start

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/autocode/project"
	"github.com/yongjohnlee80/autodoc/tui/feature/featuretest"
)

func folder(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestThePage: it opens by itself with no project, and not with one. A row, and a folder typed, are
// opened; a text that is no folder filters, and takes the row; a project whose folder is gone, picked,
// is an error, and the window stays.
func TestThePage(t *testing.T) {
	records := project.In(t.TempDir())
	one, two, gone := folder(t), folder(t), folder(t)
	for _, d := range []string{gone, two, one} {
		if _, err := records.Open(d); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	c := featuretest.NewScripted("")
	cur := records.Hold(project.Project{})
	cur.Use(c)
	p := New(c, records, cur, "/src/away")
	pick := p.Picks()["project"]
	p.Started()
	if len(c.Opened) != 1 || p.pick.List.Len() != 3 {
		t.Fatalf("with no project: opened %q, with %d rows", c.Opened, p.pick.List.Len())
	}
	at := func(root string) int {
		for i, x := range p.pick.List.All() {
			if x.Root == root {
				return i
			}
		}
		t.Fatalf("%s is not listed", root)
		return -1
	}
	pick.EnterRow(at(one))
	if cur.Root() != one {
		t.Errorf("a row chosen: in %q (%q)", cur.Root(), c.Failures)
	}
	pick.Accept(at(one), " "+two+" ")
	if cur.Root() != two {
		t.Errorf("a folder typed: in %q (%q)", cur.Root(), c.Failures)
	}
	p.Open()
	pick.Filter(filepath.Base(one))
	pick.Accept(at(one), filepath.Base(one))
	if cur.Root() != one {
		t.Errorf("a filter typed: in %q (%q)", cur.Root(), c.Failures)
	}
	p.Open()
	pick.EnterRow(at(gone))
	if cur.Root() != one || len(c.Failures) != 1 {
		t.Errorf("a folder that is gone: in %q, said %q", cur.Root(), c.Failures)
	}
	n := len(c.Opened)
	p.Started()
	if len(c.Opened) != n {
		t.Error("the page opened by itself with a project")
	}
}

// TestASlowDiskHoldsNothing: a typed folder is looked at off the loop. The page dismissed meanwhile, or
// another accepted, or a row chosen in either way, the first is not opened.
func TestASlowDiskHoldsNothing(t *testing.T) {
	records := project.In(t.TempDir())
	one, two, three := folder(t), folder(t), folder(t)
	c := &featuretest.HeldCore{ScriptedCore: featuretest.NewScripted("")}
	cur := records.Hold(project.Project{})
	cur.Use(c)
	p := New(c, records, cur, "")
	pick := p.Picks()["project"]
	finish := func() {
		for i := 0; i < len(c.Held); i++ {
			c.Run(i)
		}
	}
	pick.Accept(0, one)
	if cur.Root() != "" || len(c.Closed) != 0 {
		t.Fatal("the folder was looked at on the loop")
	}
	pick.Dismiss()
	finish()
	if cur.Root() != "" {
		t.Errorf("dismissed, and opened: %q", cur.Root())
	}
	pick.Accept(0, one)
	pick.Accept(0, two)
	finish()
	if cur.Root() != two {
		t.Errorf("two accepted: in %q, want the last, %q (%q)", cur.Root(), two, c.Failures)
	}
	for how, choose := range map[string]func(){
		"filtered for and accepted": func() { pick.Accept(0, filepath.Base(three)) },
		"entered":                   func() { pick.EnterRow(0) },
	} {
		cur.Switch(two, func(error) {})
		p.pick.SetAll([]project.Project{{Root: three}})
		pick.Filter("")
		finish()
		pick.Accept(0, one)
		look := len(c.Held) - 1
		choose()
		for i := look + 1; i < len(c.Held); i++ {
			c.Run(i)
		}
		c.Run(look) // the disk answers for the typed folder last
		finish()
		if cur.Root() != three {
			t.Errorf("a folder typed, then a row %s: in %q, want the row's, %q (%q)", how, cur.Root(), three, c.Failures)
		}
	}
}

// TestTyped: a whole path, ~ included, and nothing else.
func TestTyped(t *testing.T) {
	home := folder(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, "in"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{"": "", "in": "", "~": home, "~/in": filepath.Join(home, "in"), "~in": "",
		filepath.Join(home, "none"): filepath.Join(home, "none"), home: home} {
		if got := typed(text); filepath.Clean(got) != filepath.Clean(want) {
			t.Errorf("typed(%q) = %q, want %q", text, got, want)
		}
	}
	for path, want := range map[string]bool{home: true, filepath.Join(home, "file"): false, filepath.Join(home, "none"): false} {
		if isFolder(path) != want {
			t.Errorf("isFolder(%q) is %v", path, !want)
		}
	}
	if strings.Contains(typed("~root"), home) {
		t.Error("~root is read as the user's own home")
	}
}

func TestALongPathKeepsItsEnd(t *testing.T) {
	for path, want := range map[string]string{"/src/한글": "/src/한글", "/home/someone/src/한글": "…/src/한글"} {
		if got := lastOf(path, 8); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}
