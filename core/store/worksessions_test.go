package store

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func work(id string) WorkSession {
	return WorkSession{ID: id, Name: "handbook, today", Product: "autodoc", WorkspaceUID: "u1", Workspace: "handbook", Scope: "autodoc:session-" + id, Created: 100, LastAttached: 100}
}

func ev(no, at int64, what, who, detail string) WorkEvent {
	return WorkEvent{No: no, At: at, What: what, Who: who, Detail: detail}
}

func nos(events []WorkEvent) (out []int64) {
	for _, e := range events {
		out = append(out, e.No)
	}
	return out
}

// TestAWorkSessionsReports make its row once and keep each event once, in the order of their numbers,
// whatever order and how often they come; and the user's name and layout stay.
func TestAWorkSessionsReports(t *testing.T) {
	ctx, s := context.Background(), openStore(t)
	report := func(want int64, events ...WorkEvent) {
		t.Helper()
		if last, err := s.ReportWorkSession(ctx, work("a"), events); err != nil || last != want {
			t.Fatalf("the report answers %d, %v; want %d", last, err, want)
		}
	}
	report(2, ev(2, 120, WorkAttached, "", ""), ev(1, 100, WorkMade, "", ""))
	if err := s.RenameWorkSession(ctx, "a", " my week "); err != nil {
		t.Fatal(err)
	}
	if err := s.LayWorkSession(ctx, "a", `{"open":["a.md"]}`); err != nil {
		t.Fatal(err)
	}
	report(4, ev(1, 100, WorkMade, "", ""), ev(2, 999, "changed", "", ""), ev(4, 150, WorkDetached, "", ""), ev(3, 130, "agent_started", "milo", "claude"))
	report(4) // nothing new
	report(4, ev(3, 130, "agent_started", "milo", "claude"))
	w, events, err := s.WorkSession(ctx, "a")
	if err != nil || !reflect.DeepEqual(nos(events), []int64{1, 2, 3, 4}) || events[1].What != WorkAttached || events[2].Who != "milo" {
		t.Fatalf("its events are %+v, %v", events, err)
	}
	if w.Name != "my week" || w.Layout != `{"open":["a.md"]}` || w.State != WorkLive || w.LastAttached != 150 || w.Created != 100 || w.Ended != nil {
		t.Errorf("it is %+v", w)
	}
	moved := work("a")
	moved.WorkspaceUID, moved.Workspace = "u2", "recipes"
	if _, err := s.ReportWorkSession(ctx, moved, []WorkEvent{ev(9, 200, WorkOver, "", "the user ended it")}); err != nil {
		t.Fatal(err)
	}
	if w, _, _ := s.WorkSession(ctx, "a"); w.State != WorkEnded || w.Ended == nil || *w.Ended != 200 || w.Why != "the user ended it" || w.Workspace != "recipes" || w.Name != "my week" {
		t.Errorf("after its end it is %+v", w)
	}
}

// TestALostWorkSession is one whose process went, and is live again when that was a mistake. An ended one
// is never lost.
func TestALostWorkSession(t *testing.T) {
	ctx, s := context.Background(), openStore(t)
	for _, id := range []string{"a", "b"} {
		if _, err := s.ReportWorkSession(ctx, work(id), []WorkEvent{ev(1, 100, WorkMade, "", "")}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.LoseWorkSession(ctx, "a", 300, "the computer restarted"); err != nil {
		t.Fatal(err)
	}
	if err := s.LoseWorkSession(ctx, "a", 400, "again"); err != nil {
		t.Fatal(err)
	}
	if w, _, _ := s.WorkSession(ctx, "a"); w.State != WorkLost || *w.Ended != 300 || w.Why != "the computer restarted" {
		t.Errorf("it is %+v", w)
	}
	if _, err := s.ReportWorkSession(ctx, work("a"), nil); err != nil {
		t.Fatal(err)
	}
	if w, _, _ := s.WorkSession(ctx, "a"); w.State != WorkLive || w.Ended != nil || w.Why != "" {
		t.Errorf("after it spoke it is %+v", w)
	}
	if _, err := s.ReportWorkSession(ctx, work("b"), []WorkEvent{ev(2, 200, WorkOver, "", "x")}); err != nil {
		t.Fatal(err)
	}
	if err := s.LoseWorkSession(ctx, "b", 300, "y"); err != nil {
		t.Fatal(err)
	}
	if w, _, _ := s.WorkSession(ctx, "b"); w.State != WorkEnded || w.Why != "x" {
		t.Errorf("an ended one is %+v", w)
	}
	if err := s.LoseWorkSession(ctx, "none", 1, ""); !errors.Is(err, ErrNoWorkSession) {
		t.Errorf("one that isn't there: %v", err)
	}
}

// TestTheListOfWorkSessions: a product's own, every live one first, then the rest, the last used first.
func TestTheListOfWorkSessions(t *testing.T) {
	ctx, s := context.Background(), openStore(t)
	for i, id := range []string{"old", "new", "over1", "over2", "over3"} {
		w := work(id)
		w.LastAttached = int64(1000 + i)
		events := []WorkEvent{ev(1, 100, WorkMade, "", "")}
		if strings.HasPrefix(id, "over") {
			events = append(events, ev(2, 2000, WorkOver, "", ""))
		}
		if _, err := s.ReportWorkSession(ctx, w, events); err != nil {
			t.Fatal(err)
		}
	}
	other := work("theirs")
	other.Product = "autocode"
	if _, err := s.ReportWorkSession(ctx, other, nil); err != nil {
		t.Fatal(err)
	}
	for limit, want := range map[uint64][]string{100: {"new", "old", "over3", "over2", "over1"}, 1: {"new", "old", "over3"}} {
		l, err := s.WorkSessions(ctx, "autodoc", limit)
		var got []string
		for _, w := range l {
			got = append(got, w.ID)
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("with a limit of %d: %v, %v; want %v", limit, got, err, want)
		}
	}
	again := work("old")
	again.Created = 7
	if _, err := s.ReportWorkSession(ctx, again, nil); !errors.Is(err, ErrWorkSession) {
		t.Errorf("another session under an old id: %v", err)
	}
	stolen := work("theirs")
	if _, err := s.ReportWorkSession(ctx, stolen, nil); !errors.Is(err, ErrWorkSession) {
		t.Errorf("another product's session reported: %v", err)
	}
}

// TestOldWorkEventsGo, but none of a live session's, and no session goes.
func TestOldWorkEventsGo(t *testing.T) {
	ctx, s := context.Background(), openStore(t)
	for _, id := range []string{"live", "ended"} {
		events := []WorkEvent{ev(1, 100, WorkMade, "", ""), ev(2, 500, "agent_started", "milo", "")}
		if id == "ended" {
			events = append(events, ev(3, 600, WorkOver, "", ""))
		}
		if _, err := s.ReportWorkSession(ctx, work(id), events); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PruneWorkEvents(ctx, 500); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][]int64{"live": {1, 2}, "ended": {2, 3}} {
		if _, events, err := s.WorkSession(ctx, id); err != nil || !reflect.DeepEqual(nos(events), want) {
			t.Errorf("%s has events %v, %v; want %v", id, nos(events), err, want)
		}
	}
	if err := s.RenameWorkSession(ctx, "live", "x"); err != nil {
		t.Fatal(err)
	}
	if last, err := s.ReportWorkSession(ctx, work("ended"), []WorkEvent{ev(1, 100, WorkMade, "", "")}); err != nil || last != 3 {
		t.Errorf("an event that was pruned, sent again: %d, %v", last, err)
	}
	if err := s.PruneWorkEvents(ctx, 10_000); err != nil {
		t.Fatal(err)
	}
	// with none of its events left, all of them sent again, and one more
	again := []WorkEvent{ev(1, 100, WorkMade, "", ""), ev(2, 500, "agent_started", "milo", ""), ev(3, 600, WorkOver, "", "")}
	if last, err := s.ReportWorkSession(ctx, work("ended"), again); err != nil || last != 3 {
		t.Errorf("all of them, sent again: %d, %v", last, err)
	}
	if _, events, err := s.WorkSession(ctx, "ended"); err != nil || len(events) != 0 {
		t.Errorf("they came back: %v, %v", nos(events), err)
	}
	if last, err := s.ReportWorkSession(ctx, work("ended"), append(again, ev(4, 700, "x", "", ""))); err != nil || last != 4 {
		t.Errorf("with a new one: %d, %v", last, err)
	}
	if _, events, err := s.WorkSession(ctx, "ended"); err != nil || !reflect.DeepEqual(nos(events), []int64{4}) {
		t.Errorf("then its events are %v, %v", nos(events), err)
	}
	if l, err := s.WorkSessions(ctx, "autodoc", 10); err != nil || len(l) != 2 {
		t.Errorf("the sessions are %+v, %v", l, err)
	}
}

// TestWhatAWorkSessionCantBe: refused whole, and nothing is kept.
func TestWhatAWorkSessionCantBe(t *testing.T) {
	ctx, s := context.Background(), openStore(t)
	for name, change := range map[string]func(*WorkSession, *WorkEvent){
		"no id":             func(w *WorkSession, _ *WorkEvent) { w.ID = "" },
		"no product":        func(w *WorkSession, _ *WorkEvent) { w.Product = "" },
		"no name":           func(w *WorkSession, _ *WorkEvent) { w.Name = "" },
		"a NUL":             func(w *WorkSession, _ *WorkEvent) { w.Folder = "a\x00b" },
		"no UTF-8":          func(w *WorkSession, _ *WorkEvent) { w.Workspace = "\xff" },
		"too long":          func(w *WorkSession, _ *WorkEvent) { w.Name = strings.Repeat("a", MaxWorkText+1) },
		"no time":           func(w *WorkSession, _ *WorkEvent) { w.Created = 0 },
		"an event of no no": func(_ *WorkSession, e *WorkEvent) { e.No = 0 },
		"one that is none":  func(_ *WorkSession, e *WorkEvent) { e.What = "" },
	} {
		w, e := work("a"), ev(1, 100, WorkMade, "", "")
		change(&w, &e)
		if _, err := s.ReportWorkSession(ctx, w, []WorkEvent{e}); !errors.Is(err, ErrWorkSession) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"", "  ", "a\nb"} {
		if err := s.RenameWorkSession(ctx, "a", name); !errors.Is(err, ErrWorkSession) {
			t.Errorf("the name %q: %v", name, err)
		}
	}
	if l, err := s.WorkSessions(ctx, "autodoc", 10); err != nil || len(l) != 0 {
		t.Errorf("kept all the same: %+v, %v", l, err)
	}
}

// TestTwoWorkSessionsOfOneName: the second has a number, another product's hasn't, and a report never
// changes a name.
func TestTwoWorkSessionsOfOneName(t *testing.T) {
	ctx, s := context.Background(), openStore(t)
	for _, c := range []struct{ id, product, want string }{{"a", "autodoc", "kb, 31 Dec 15:24"}, {"b", "autodoc", "kb, 31 Dec 15:24 (2)"}, {"c", "autodoc", "kb, 31 Dec 15:24 (3)"},
		{"d", "autocode", "kb, 31 Dec 15:24"}} {
		w := work(c.id)
		w.Product, w.Name = c.product, "kb, 31 Dec 15:24"
		for range 2 {
			if _, err := s.ReportWorkSession(ctx, w, nil); err != nil {
				t.Fatal(err)
			}
		}
		if got, _, err := s.WorkSession(ctx, c.id); err != nil || got.Name != c.want {
			t.Errorf("%s is called %q, %v; want %q", c.id, got.Name, err, c.want)
		}
	}
}
