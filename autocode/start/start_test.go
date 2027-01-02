package start

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/autocode/project"
	"github.com/yongjohnlee80/autodoc/tui/feature"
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

// TestThePageWithNoAutoDoc: where none answers the page opens by itself too, and not a second time when one does
// later, whether it was closed meanwhile or not.
func TestThePageWithNoAutoDoc(t *testing.T) {
	c := featuretest.NewScripted("")
	cur := project.In(t.TempDir()).Hold(project.Project{})
	cur.Use(c)
	p := New(c, project.In(t.TempDir()), cur, "")
	var _ feature.Unconnected = p
	p.Unconnected()
	if len(c.Opened) != 1 || c.Opened[0] != "projectPick" {
		t.Fatalf("with no AutoDoc it opened %q", c.Opened)
	}
	p.Started()
	if len(c.Opened) != 1 {
		t.Errorf("once AutoDoc answered it opened %q", c.Opened)
	}
}

// unsaved is a window with unsaved text: it goes on to a new project when then is run, and not by itself.
type unsaved struct {
	*featuretest.ScriptedCore
	then func()
}

func (u *unsaved) BeforeNewProject(then func()) { u.then = then }

// TestNothingIsMadeBeforeTheAnswer: with unsaved text there is no folder until the user has answered, and a user who
// stays has none. What stands against the folder is said without that question.
func TestNothingIsMadeBeforeTheAnswer(t *testing.T) {
	records, in := project.In(t.TempDir()), folder(t)
	c := &unsaved{ScriptedCore: featuretest.NewScripted("")}
	cur := records.Hold(project.Project{})
	cur.Use(c)
	p := New(c, records, cur, "")
	dir := filepath.Join(in, "fresh")
	there := func() bool { _, err := os.Stat(dir); return err == nil }

	if err := os.MkdirAll(filepath.Join(in, "full", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	p.New()
	p.placed(in)
	p.named("full")
	p.create()
	if note, _ := c.Sets["App.projectNewNote"].(string); c.then != nil || !strings.Contains(note, "there") {
		t.Errorf("a folder with something in it: asked about unsaved text %v, says %q", c.then != nil, note)
	}

	p.named("fresh")
	p.create()
	if c.then == nil || there() || cur.Root() != "" {
		t.Fatalf("before the answer: asked %v, the folder is there %v, in %q", c.then != nil, there(), cur.Root())
	}
	stale := c.then // the user stays, and makes it again
	p.create()
	stale()
	if there() {
		t.Error("an answer to the question before made the folder")
	}
	c.then()
	if !there() || cur.Root() != dir {
		t.Errorf("after the answer: the folder is there %v, in %q (%q)", there(), cur.Root(), c.Failures)
	}

	c.then = nil
	asked := filepath.Join(in, "typed")
	p.make(asked, false, nil) // a path typed on the page, and its folder asked about
	if _, err := os.Stat(asked); err == nil || c.then == nil {
		t.Errorf("a typed path: asked %v, its folder %v", c.then != nil, err)
	}
}

// TestAPlaceThatCantBeWrittenIn: it is said before the question about unsaved text, however deep in it the project
// would be, and where it can be written nothing is left of the look.
func TestAPlaceThatCantBeWrittenIn(t *testing.T) {
	in := folder(t)
	if err := cantBeMade(filepath.Join(in, "a", "b")); err != nil {
		t.Errorf("a place that can be written in: %v", err)
	}
	if es, err := os.ReadDir(in); err != nil || len(es) != 0 {
		t.Errorf("the look left %v (%v)", es, err)
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a folder's mode shuts nobody out here")
	}
	if err := os.Chmod(in, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(in, 0o700) })
	records := project.In(t.TempDir())
	c := &unsaved{ScriptedCore: featuretest.NewScripted("")}
	cur := records.Hold(project.Project{})
	cur.Use(c)
	p := New(c, records, cur, "")
	p.New()
	p.placed(in)
	p.named("fresh")
	p.create()
	note, _ := c.Sets["App.projectNewNote"].(string)
	if c.then != nil || !strings.Contains(note, "permission denied") || strings.Contains(note, ".autocode-") {
		t.Errorf("a place that is shut: asked %v, says %q", c.then != nil, note)
	}
	if err := cantBeMade(filepath.Join(in, "a", "b")); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("deep in it: %v", err)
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
	for path, want := range map[string]at{home: {there: true, folder: true}, filepath.Join(home, "file"): {there: true}, filepath.Join(home, "none"): {}} {
		if got := lookAt(path); got != want {
			t.Errorf("at %s: %+v, want %+v", path, got, want)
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

// onPage is the start page in a window on the project at root, "" for none.
func onPage(t *testing.T, root string) (*Page, *project.Current, *featuretest.ScriptedCore) {
	t.Helper()
	records := project.In(t.TempDir())
	c := featuretest.NewScripted("")
	cur := records.Hold(project.Project{Root: root})
	cur.Use(c)
	return New(c, records, cur, ""), cur, c
}

// TestAFolderThatIsntThere is made when the user says so, with those above it, and opened. A file, a word that no
// project has, and a word typed after that are answered in the page, which stays.
func TestAFolderThatIsntThere(t *testing.T) {
	p, cur, c := onPage(t, "")
	pick, in := p.Picks()["project"], folder(t)
	p.Open()
	dir := filepath.Join(in, "a", "new")
	pick.Accept(-1, dir)
	if _, err := os.Stat(dir); err == nil || cur.Root() != "" || len(c.Asked) != 1 || !strings.Contains(c.Asked[0].Text, "make_text") {
		t.Fatalf("typed: in %q, asked %+v, the folder's error %v", cur.Root(), c.Asked, err)
	}
	if len(c.Closed) != 0 {
		t.Errorf("the page closed before the answer: %q", c.Closed)
	}
	c.Asked[0].OnYes()
	if cur.Root() != dir || !slices.Contains(c.Closed, "projectPick") {
		t.Errorf("yes: in %q, closed %q, said %q", cur.Root(), c.Closed, c.Failures)
	}

	file := filepath.Join(in, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{"": "empty", file: "a_file", "nothing": "not_found", "work/greeter": "not_found"} {
		p.Open()
		closed := len(c.Closed)
		pick.Filter(text)
		pick.Accept(-1, text)
		if note, _ := c.Sets["App.projectNote"].(string); !strings.Contains(note, want) || len(c.Closed) != closed || cur.Root() != dir {
			t.Errorf("%s: the page says %q, in %q", text, note, cur.Root())
		}
		pick.Filter(text + "x")
		if note := c.Sets["App.projectNote"]; note != "" {
			t.Errorf("%s, then more: the page still says %q", text, note)
		}
	}
	// one that can't be made: under a file
	pick.Accept(-1, filepath.Join(file, "below"))
	if n := len(c.Asked); n > 1 {
		c.Asked[n-1].OnYes()
	}
	if len(c.Failures) != 1 || cur.Root() != dir {
		t.Errorf("below a file: said %q, in %q", c.Failures, cur.Root())
	}
}

// TestAFolderLookedFor: it starts beside the project open now, and the one chosen is opened.
func TestAFolderLookedFor(t *testing.T) {
	one, two := folder(t), folder(t)
	p, cur, c := onPage(t, one)
	cmds := p.Commands()
	if err := cmds["App.browseProject"].Run(nil); err != nil {
		t.Fatal(err)
	}
	if got := c.Sets["App.projectFolder"]; got != filepath.Dir(one) || c.Opened[len(c.Opened)-1] != "projectFolder" {
		t.Errorf("it looks in %v, opened %q", got, c.Opened)
	}
	p.chosen(two)
	if cur.Root() != two {
		t.Errorf("chosen: in %q (%q)", cur.Root(), c.Failures)
	}
}

// TestANewProject: what is written down makes a folder, which is shown before, or is refused with why, the dialog
// staying; a folder with something in it is never taken for a new one. With git, a repository is in it.
func TestANewProject(t *testing.T) {
	old := folder(t)
	p, cur, c := onPage(t, old)
	in := folder(t)
	p.New()
	if c.Opened[len(c.Opened)-1] != "projectNew" || c.Sets["App.projectNewPlace"] != filepath.Dir(old) {
		t.Fatalf("opened %q, in the folder %v", c.Opened, c.Sets["App.projectNewPlace"])
	}
	refused := func(what, why string) {
		t.Helper()
		opened := len(c.Opened)
		p.create()
		if note, _ := c.Sets["App.projectNewNote"].(string); !strings.Contains(note, why) || len(c.Opened) != opened+1 || cur.Root() != old {
			t.Errorf("%s: says %q, in %q, opened %q", what, note, cur.Root(), c.Opened[opened:])
		}
	}
	refused("no name", "no_name")
	for _, name := range []string{"a/b", `a\b`, "..", "."} {
		p.named(name)
		refused(name, "bad_name")
	}
	p.named(" greeter ")
	p.placed("work")
	refused("no whole path", "bad_place")
	p.placeChosen(in)
	if err := os.MkdirAll(filepath.Join(in, "greeter", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	refused("a folder with something in it", "there")
	if err := os.WriteFile(filepath.Join(in, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p.placed(filepath.Join(in, "file"))
	refused("a place that is a file", "make_failed")
	p.placeChosen(in)
	p.named("fresh")
	dir := filepath.Join(in, "fresh")
	if says, _ := c.Sets["App.projectNewPath"].(string); !strings.Contains(says, "path") {
		t.Errorf("before it is made the dialog says %q", says)
	}
	if err := p.Commands()["App.toggleProjectNewGit"].Run(nil); err != nil || c.Sets["App.projectNewGit"] != true {
		t.Errorf("git: %v, %v", c.Sets["App.projectNewGit"], err)
	}
	t.Setenv("GIT_DIR", filepath.Join(in, "elsewhere"))
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(in, "objects"))
	p.create()
	if cur.Root() != dir || len(c.Failures) != 0 {
		t.Fatalf("made: in %q, said %q", cur.Root(), c.Failures)
	}
	if c.Sets["App.projectGitThere"] == true {
		if _, err := os.Stat(filepath.Join(dir, ".git", "HEAD")); err != nil {
			t.Errorf("no repository in it: %v", err)
		}
	}
	for _, name := range []string{"elsewhere", "objects"} {
		if _, err := os.Stat(filepath.Join(in, name)); err == nil {
			t.Errorf("the repository, or a part of it, went to %s, where this program's own variables say", name)
		}
	}
}
