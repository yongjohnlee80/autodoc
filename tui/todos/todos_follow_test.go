package todos

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/tui/feature/featuretest"
)

// followRig is another program's todos panel, shown, over KBs a and b, each with a store of its own,
// and a store "far" that is no KB's. gone are the ids of the stores no longer listed.
func followRig(ws string) (*Todos, *featuretest.ScriptedCore, map[string]bool) {
	c, gone := newScripted(ws), map[string]bool{}
	c.Shown = true
	c.Answers["todos.stores"] = func([]any) (any, error) {
		var out []any
		for _, id := range []string{"a", "b", "far"} {
			if !gone[id] {
				out = append(out, map[string]any{"id": "id-" + id, "path": "/" + id + "/.todo-list", "roots": []any{"/" + id}})
			}
		}
		return out, nil
	}
	c.Answers["todos.resolve"] = func(p []any) (any, error) {
		return map[string]any{"store": fmt.Sprintf("/%v/.todo-list", p[0])}, nil
	}
	c.Answers["todos.add"] = func([]any) (any, error) { return map[string]any{"id": "new", "status": "open"}, nil }
	t := New(c)
	t.FollowKB()
	return t, c, gone
}

func enterKB(t *Todos, c *featuretest.ScriptedCore, ws string) {
	c.WS = ws
	c.Epoch++
	if ws == "" {
		t.NoWorkspace()
		return
	}
	t.Entered(ws)
}

func shownStore(t *Todos) string {
	if t.cur == nil {
		return ""
	}
	return t.cur.title()
}

// added is where the tasks added went, in order.
func added(c *featuretest.ScriptedCore) []string {
	var out []string
	for _, x := range c.Calls {
		if s, ok := strings.CutPrefix(x, "todos.add["); ok {
			out = append(out, s[:strings.IndexByte(s, ' ')])
		}
	}
	return out
}

// TestThePanelFollowsTheKB: the KB's store is shown, and the next one's once it is entered. A line
// open for a new task closes with the KB, so the next task is the new KB's; the line names its store.
// With no KB no store is shown. AutoDoc's own panel keeps the store it showed.
func TestThePanelFollowsTheKB(t *testing.T) {
	td, c, _ := followRig("a")
	enterKB(td, c, "a")
	if got := shownStore(td); got != "a" {
		t.Fatalf("on a the panel shows %q", got)
	}
	td.add()
	if got := c.Sets["App.todoNewTitle"]; got != "new task in a" {
		t.Errorf("the line for a new task says %q", got)
	}
	enterKB(td, c, "b")
	if got := shownStore(td); got != "b" || !slices.Contains(c.Closed, "todoNew") {
		t.Errorf("on b the panel shows %q, the line for a's task closed: %v", got, slices.Contains(c.Closed, "todoNew"))
	}
	td.add()
	td.addTitle("one")
	if got := added(c); !slices.Equal(got, []string{"b"}) {
		t.Errorf("the task went to %q, want b", got)
	}
	c.Shown = false // closed: the stores are listed as it opens again, and none is shown till then
	enterKB(td, c, "a")
	if got := shownStore(td); got != "" {
		t.Errorf("closed as a was entered, the panel holds the store %q still", got)
	}
	c.Shown = true
	enterKB(td, c, "")
	if got := shownStore(td); got != "" || c.Sets["App.todoHasStore"] != false {
		t.Errorf("with no KB the panel shows %q", got)
	}

	own, cc, _ := followRig("a")
	own.follows = false
	own.list()
	enterKB(own, cc, "b")
	own.list()
	if got := shownStore(own); got != "a" {
		t.Errorf("AutoDoc's own panel shows %q after b was entered, want the store it showed", got)
	}
}

// TestAStoreAskedForTheKBBeforeIsDropped: a's store is still being resolved as b is entered. Its
// answer, which comes last, is not shown over b's; nor at all, with the panel closed meanwhile.
func TestAStoreAskedForTheKBBeforeIsDropped(t *testing.T) {
	for _, open := range []bool{true, false} {
		t.Run(map[bool]string{true: "open", false: "closed"}[open], func(t *testing.T) { storeAskedBefore(t, open) })
	}
}

func storeAskedBefore(t *testing.T, open bool) {
	td, c, _ := followRig("a")
	c.Deferred = true
	td.kb = "a"
	td.list()
	step := func() { c.Deliver(0) }
	step() // the stores
	step() // the labels: a's resolve is out now
	late := c.Pending
	c.Pending = nil
	c.Shown = open
	enterKB(td, c, "b")
	for len(c.Pending) > 0 {
		c.Deliver(0)
	}
	for _, f := range late {
		f()
	}
	want := map[bool]string{true: "b", false: ""}[open]
	if got := shownStore(td); got != want {
		t.Errorf("the panel shows %q, want %q", got, want)
	}
}

// TestAPinnedStoreStays: a store the user picks that is not the KB's stays through a change of KB, and
// with none, and is marked. It is let go when the KB's is picked, and, said, when it is gone.
func TestAPinnedStoreStays(t *testing.T) {
	td, c, gone := followRig("a")
	enterKB(td, c, "a")
	row := func(name string) int {
		return slices.IndexFunc(td.stores, func(s *todoStore) bool { return s.title() == name })
	}
	marked := func() []string {
		var out []string
		for _, s := range td.stores {
			if s.pinned {
				out = append(out, s.title())
			}
		}
		return out
	}
	td.storeChosen(row("far"))
	for _, ws := range []string{"b", "", "a"} {
		enterKB(td, c, ws)
		if got := shownStore(td); got != "far" || !slices.Equal(marked(), []string{"far"}) {
			t.Fatalf("on %q the panel shows %q, marked %q; want far, pinned", ws, got, marked())
		}
	}
	td.storeChosen(row("a"))
	enterKB(td, c, "b")
	if got := shownStore(td); got != "b" || len(marked()) != 0 {
		t.Errorf("the KB's store picked, and b entered: %q shown, %q marked", got, marked())
	}
	td.storeChosen(row("far"))
	gone["far"] = true
	td.list()
	if got := shownStore(td); got != "b" || !slices.ContainsFunc(c.Notes, func(n string) bool { return strings.Contains(n, "the pinned store far is no longer listed") }) {
		t.Errorf("the pinned store gone: %q shown, said %q", got, c.Notes)
	}
}

// TestARenamedKBKeepsItsStore: the KB in use has another name, with nothing entered. The next task goes
// to it by that name.
func TestARenamedKBKeepsItsStore(t *testing.T) {
	td, c, _ := followRig("a")
	enterKB(td, c, "a")
	c.Answers["todos.resolve"] = func([]any) (any, error) { return map[string]any{"store": "/a/.todo-list"}, nil }
	c.WS = "a2"
	c.Shown = false // nothing is listed again: the store shown is what the task goes to
	td.Listed()
	td.add()
	td.addTitle("one")
	if got := added(c); !slices.Equal(got, []string{"a2"}) || shownStore(td) != "a" {
		t.Errorf("the task went to %q, with %q shown", got, shownStore(td))
	}
}
