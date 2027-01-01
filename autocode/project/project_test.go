package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// clocked are records in a folder of the test's own, each opening a second after the last.
func clocked(t *testing.T) *Records {
	t.Helper()
	rs := In(t.TempDir())
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rs.now = func() time.Time { at = at.Add(time.Second); return at }
	return rs
}

func folder(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func roots(ps []Project) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Root)
	}
	return out
}

// TestAProjectIsItsFolder: opening one writes its record and nothing in the folder. A relative path and
// a link are the folder they lead to. A file, and a path that is not there, are refused.
func TestAProjectIsItsFolder(t *testing.T) {
	rs, dir := clocked(t), folder(t)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := rs.Open(dir + string(filepath.Separator) + "." + string(filepath.Separator))
	if err != nil || p != (Project{Root: dir}) {
		t.Fatalf("Open = %+v, %v; want %s", p, err, dir)
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Errorf("opening it left %d entries in the folder, want its one file", len(es))
	}
	if runtime.GOOS != "windows" { // a link there needs a privilege
		link := filepath.Join(folder(t), "link")
		if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		if p, err := rs.Open(link); err != nil || p.Root != dir {
			t.Errorf("through a link: %+v, %v", p, err)
		}
	}
	for _, bad := range []string{filepath.Join(dir, "main.go"), filepath.Join(dir, "gone")} {
		if _, err := rs.Open(bad); err == nil {
			t.Errorf("%s was opened", bad)
		}
	}
	if got, _ := rs.Recent(); len(got) != 1 {
		t.Errorf("the records are %+v, want the one project", got)
	}
}

// TestThePageOfProjects: with none opened yet, "" is the start page. Then the last opened comes first,
// and "" opens it; its folder gone, "" is the start page, not another project.
func TestThePageOfProjects(t *testing.T) {
	rs, a, b := clocked(t), folder(t), folder(t)
	if p, err := rs.Open(""); err != nil || p != (Project{}) {
		t.Fatalf("nothing opened yet: %+v, %v", p, err)
	}
	for _, d := range []string{a, b, a} {
		if _, err := rs.Open(d); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := rs.Recent(); err != nil || !slices.Equal(roots(got), []string{a, b}) {
		t.Errorf("the page lists %q, %v", roots(got), err)
	}
	if p, err := rs.Open(""); err != nil || p.Root != a {
		t.Errorf("the last opened: %+v, %v", p, err)
	}
	if err := os.RemoveAll(a); err != nil {
		t.Fatal(err)
	}
	if p, err := rs.Open(""); err != nil || p != (Project{}) {
		t.Errorf("the last one's folder gone: %+v, %v; want the start page", p, err)
	}
	if got, _ := rs.Recent(); !slices.Equal(roots(got), []string{a, b}) {
		t.Errorf("the page lists %q, want the one that is gone still", roots(got))
	}
}

// TestARecordKeepsWhatItDoesNotKnow: a field another AutoCode wrote stays through each change, and a
// record that cannot be read is an error, left as it is.
func TestARecordKeepsWhatItDoesNotKnow(t *testing.T) {
	rs, dir := clocked(t), folder(t)
	if _, err := rs.Open(dir); err != nil {
		t.Fatal(err)
	}
	file := rs.path(dir)
	var m map[string]any
	b, _ := os.ReadFile(file)
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["buffers"] = []any{"main.go", map[string]any{"line": 7.0}}
	b, _ = json.Marshal(m)
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rs.Hold(Project{Root: dir}).SetKB("notes"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(file)
	var got map[string]any
	_ = json.Unmarshal(b, &got)
	if !reflect.DeepEqual(got["buffers"], m["buffers"]) || got["kb"] != "notes" || got["root"] != dir {
		t.Errorf("the record is %s", b)
	}
	if err := os.WriteFile(file, []byte("{half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.Open(dir); err == nil {
		t.Error("a record that cannot be read was opened")
	}
	if b, _ := os.ReadFile(file); string(b) != "{half" {
		t.Errorf("it is %q now", b)
	}
}

// TestTwoWindowsChangeOneRecord: changes made at one moment all land; and of a rename in one window and
// a choice in the other, in both orders, the choice is what is left.
func TestTwoWindowsChangeOneRecord(t *testing.T) {
	rs, dir := clocked(t), folder(t)
	p, err := rs.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			if err := In(filepath.Dir(rs.dir)).change(dir, func(r record) { r.set(fmt.Sprint("f", i), "x") }); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	r, err := rs.read(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 16 {
		if r.text(fmt.Sprint("f", i)) != "x" {
			t.Errorf("change %d was lost", i)
		}
	}
	for _, chosenFirst := range []bool{true, false} {
		one, two := rs.Hold(p), rs.Hold(p)
		if err := errors.Join(one.SetKB("a"), two.SetKB("a")); err != nil {
			t.Fatal(err)
		}
		choose, rename := func() error { return two.SetKB("b") }, func() error { return one.RenameKB("a", "c") }
		steps := []func() error{rename, choose}
		if chosenFirst {
			steps = []func() error{choose, rename}
		}
		for _, s := range steps {
			if err := s(); err != nil {
				t.Fatal(err)
			}
		}
		if q, _ := rs.find(dir); q.KB != "b" || one.KB() != "c" || two.KB() != "b" {
			t.Errorf("chosen first %v: the record names %q, the windows %q and %q", chosenFirst, q.KB, one.KB(), two.KB())
		}
	}
}

// window is a host and a follower that note what they are told, and what they find as they are.
type window struct {
	leaves   bool     // its session has a project
	left     []string // the folders it went to in another session
	lookup   func()   // ends the lookup of the session to leave for
	c        *Current
	ready    map[string]bool
	inUse    string
	refuse   error
	told     []string
	prepared int
	hold     bool // the work Go was given waits, as a slow disk makes it
	held     []func()
}

func (w *window) Go(work func(context.Context) any, then func(any)) {
	run := func() { then(work(context.Background())) }
	if w.hold {
		w.held = append(w.held, run)
		return
	}
	run()
}

// run does the held work i, and what comes of it.
func (w *window) run(i int) { w.held[i]() }

// to is a Switch and how it ended; "" is one that did not end.
func (w *window) to(dir string) (err error) {
	err = errors.New("not ended")
	w.c.Switch(dir, func(e error) { err = e })
	return err
}

func (w *window) ProjectSession(folder string, still func() bool, here func()) {
	if w.leaves {
		w.lookup = func() {
			if still() {
				w.left = append(w.left, folder)
			}
		}
		return
	}
	here()
}

func (w *window) ProjectMoved() {
	w.told = append(w.told, "host: "+filepath.Base(w.c.Root()))
}

func (w *window) UseWorkspace(name string) error {
	if !w.ready[name] {
		return errors.New("not ready")
	}
	w.inUse = name
	return nil
}
func (w *window) Leaving(Project) error { w.prepared++; return w.refuse }
func (w *window) Moved(from, to Project) {
	w.told = append(w.told, fmt.Sprintf("moved %s to %s, on %s", filepath.Base(from.Root), filepath.Base(to.Root), w.inUse))
	if w.c.Project() != to {
		w.told = append(w.told, "but the window is in "+w.c.Root())
	}
}

// TestSwitch: the host hears of the move before the KB is entered, and the followers after both. A KB
// that is not ready, and a record with none, leave the one in use. The project already shown is no
// move. What is refused, by a follower or for want of a folder, changes nothing and is told to no one.
func TestSwitch(t *testing.T) {
	rs, a, b, c := clocked(t), folder(t), folder(t), folder(t)
	for d, kb := range map[string]string{a: "ka", b: "kb", c: "gone"} {
		if err := rs.Hold(Project{Root: d}).SetKB(kb); err != nil {
			t.Fatal(err)
		}
	}
	start, err := rs.Open(a)
	if err != nil || start.KB != "ka" {
		t.Fatalf("a = %+v, %v", start, err)
	}
	w := &window{ready: map[string]bool{"ka": true, "kb": true}, inUse: "ka"}
	w.c = rs.Hold(start)
	w.c.Use(w)
	w.c.Follow(w)
	refuser := &window{c: w.c}
	w.c.Follow(refuser)
	name := filepath.Base
	step := func(what, dir string, wantErr bool, inUse string, told ...string) {
		t.Helper()
		w.told = nil
		if err := w.to(dir); (err != nil) != wantErr {
			t.Errorf("%s: %v", what, err)
		}
		if !slices.Equal(w.told, told) || w.inUse != inUse {
			t.Errorf("%s: told %q on %s, want %q on %s", what, w.told, w.inUse, told, inUse)
		}
	}
	step("to b", b, false, "kb", "host: "+name(b), "moved "+name(a)+" to "+name(b)+", on kb")
	step("to b again", b, false, "kb")
	step("to c, its KB not ready", c, false, "kb", "host: "+name(c), "moved "+name(b)+" to "+name(c)+", on kb")
	refuser.refuse = errors.New("a debug session runs")
	before, _ := rs.Recent()
	step("refused", a, true, "kb")
	if w.c.Root() != c || w.prepared == 0 {
		t.Errorf("refused, the window is in %s", w.c.Root())
	}
	if after, _ := rs.Recent(); !slices.Equal(roots(after), roots(before)) {
		t.Errorf("a move that was refused is noted as an opening: %q", roots(after))
	}
	refuser.refuse = nil
	step("to a folder that is not there", filepath.Join(a, "gone"), true, "kb")
	if err := w.to(filepath.Join(a, "gone")); err == nil || strings.Contains(err.Error(), "still in") {
		t.Errorf("a folder that is not there: %v", err)
	}
	step("to a", a, false, "ka", "host: "+name(a), "moved "+name(c)+" to "+name(a)+", on ka")

	w.leaves = true // its session has a project: the window goes to b's in another run, and nothing moves here
	before, _ = rs.Recent()
	w.told = nil
	w.c.Switch(b, func(err error) { t.Errorf("the window that leaves hears of it: %v", err) })
	w.lookup()
	if after, _ := rs.Recent(); !slices.Equal(w.left, []string{b}) || w.c.Root() != a || len(w.told) != 0 || !slices.Equal(roots(after), roots(before)) {
		t.Errorf("it left for %q, is in %s, told %q", w.left, w.c.Root(), w.told)
	}

	w.c.Switch(b, func(err error) { t.Errorf("the one that was chosen before hears of it: %v", err) })
	stays := 0
	w.c.Switch(a, func(error) { stays++ }) // the one it is in, chosen while b's session is looked up
	if w.lookup(); stays != 1 || len(w.left) != 1 {
		t.Errorf("it left for %q though the user chose to stay (told %d times)", w.left, stays)
	}

	none := rs.Hold(Project{}) // the start page
	if err := errors.Join(none.SetKB("x"), none.RenameKB("x", "y")); err != nil || none.KB() != "" {
		t.Errorf("with no project: %v, the KB %q", err, none.KB())
	}
}

// TestTheProjectChosenLastWins: while the disk is slow the window goes on in the project it has. Of two
// chosen meanwhile the last is moved to, whichever is read first, and the other is not heard of again.
// A follower that has something to lose by the time the record is written refuses still.
func TestTheProjectChosenLastWins(t *testing.T) {
	rs, a, b, c := clocked(t), folder(t), folder(t), folder(t)
	start, err := rs.Open(a)
	if err != nil {
		t.Fatal(err)
	}
	var ended []string
	begin := func() *window {
		w := &window{hold: true}
		w.c = rs.Hold(start)
		w.c.Use(w)
		w.c.Follow(w)
		ended = nil
		return w
	}
	choose := func(w *window, dir string) {
		w.c.Switch(dir, func(err error) { ended = append(ended, fmt.Sprintf("%s: %v", filepath.Base(dir), err)) })
	}
	for _, order := range [][]int{{0, 1}, {1, 0}} {
		w := begin()
		choose(w, b)
		choose(w, c)
		if w.c.Root() != a || len(w.told) != 0 {
			t.Errorf("with nothing read yet the window is in %s, and told %q", w.c.Root(), w.told)
		}
		for _, i := range order {
			w.run(i)
		}
		for i := 2; i < len(w.held); i++ {
			w.run(i)
		}
		if w.c.Root() != c || !slices.Equal(ended, []string{filepath.Base(c) + ": <nil>"}) {
			t.Errorf("read in the order %v: in %s, ended %q; want the last chosen alone", order, w.c.Root(), ended)
		}
		if got, _ := rs.Recent(); slices.Contains(roots(got), b) {
			t.Errorf("read in the order %v: the one not moved to is noted as opened", order)
		}
	}
	w := begin() // the first is on its way to be written as the second is chosen
	choose(w, b)
	w.run(0)
	choose(w, c)
	w.run(1)
	w.run(2)
	w.run(3)
	if w.c.Root() != c || len(ended) != 1 {
		t.Errorf("chosen while the first was written: in %s, ended %q", w.c.Root(), ended)
	}
	w = begin()
	choose(w, b)
	w.run(0)
	w.refuse = errors.New("a debug session runs")
	w.run(1)
	if w.c.Root() != a || len(w.told) != 0 || len(ended) != 1 || !strings.Contains(ended[0], "a debug session runs") {
		t.Errorf("refused as the record was written: in %s, told %q, ended %q", w.c.Root(), w.told, ended)
	}
}
