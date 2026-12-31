package worksession_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/worksession"
)

func call(t *testing.T, m *worksession.Manager, verb string, params ...any) (any, error) {
	t.Helper()
	for _, v := range m.Verbs() {
		if v.Contract.Verb == verb {
			r, err := v.Call(context.Background(), params)
			if err != nil {
				return nil, err
			}
			return module.Wire(r)
		}
	}
	t.Fatalf("no verb %s", verb)
	return nil, nil
}

// TestTheSessionVerbs, from a report to the list, the history, a name and a layout; and a live session
// whose process is dead is lost, which stays so.
func TestTheSessionVerbs(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "autodoc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	dead := map[string]bool{}
	m := worksession.New(db, func(proc string) bool { return dead[proc] })
	session := map[string]any{"id": "s1", "name": "handbook, today", "product": "autodoc", "workspace": "handbook", "proc": "p1", "created": int64(100)}
	events := []any{map[string]any{"no": int64(1), "at": int64(100), "what": "made"}, map[string]any{"no": int64(2), "at": int64(150), "what": "agent_started", "who": "milo", "detail": "claude"}}
	r, err := call(t, m, "session.report", session, events)
	if err != nil || r.(map[string]any)["last"] != int64(2) {
		t.Fatalf("the report answers %v, %v", r, err)
	}
	if _, err := call(t, m, "session.rename", "s1", "my week"); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, m, "session.layout", "s1", "{}"); err != nil {
		t.Fatal(err)
	}
	h, err := call(t, m, "session.history", "s1")
	if err != nil {
		t.Fatal(err)
	}
	s, evs := h.(map[string]any)["session"].(map[string]any), h.(map[string]any)["events"].([]any)
	if s["name"] != "my week" || s["layout"] != "{}" || s["state"] != "live" || len(evs) != 2 || evs[1].(map[string]any)["who"] != "milo" {
		t.Errorf("the history is %v", h)
	}
	if _, shown := s["proc"]; shown {
		t.Error("the process's reference is shown")
	}
	state := func() any {
		t.Helper()
		l, err := call(t, m, "session.list", "autodoc")
		if err != nil || len(l.([]any)) != 1 {
			t.Fatalf("the list is %v, %v", l, err)
		}
		return l.([]any)[0].(map[string]any)["state"]
	}
	if got := state(); got != "live" {
		t.Errorf("it is %v", got)
	}
	dead["p1"] = true
	if got := state(); got != "lost" {
		t.Errorf("with its process dead it is %v", got)
	}
	delete(dead, "p1")
	if got := state(); got != "lost" {
		t.Errorf("then it is %v", got)
	}
	if l, err := call(t, m, "session.list", "autocode"); err != nil || len(l.([]any)) != 0 {
		t.Errorf("another product's list is %v, %v", l, err)
	}
	if err := m.Sweep(context.Background(), time.Hour); err != nil {
		t.Fatal(err)
	}
	if h, err := call(t, m, "session.history", "s1"); err != nil || len(h.(map[string]any)["events"].([]any)) != 0 {
		t.Errorf("after the sweep: %v, %v", h, err)
	}
}

// TestWhatTheSessionVerbsRefuse: what can't be kept is an invalid param, and an unknown session is said.
func TestWhatTheSessionVerbsRefuse(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "autodoc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	m := worksession.New(db, func(string) bool { return false })
	good := map[string]any{"id": "s1", "name": "n", "product": "autodoc", "created": int64(1)}
	for name, p := range map[string][]any{
		"no id":                  {map[string]any{"name": "n", "product": "autodoc", "created": int64(1)}, []any{}},
		"a word it doesn't know": {map[string]any{"id": "s1", "name": "n", "product": "autodoc", "created": int64(1), "state": "ended"}, []any{}},
		"events that are none":   {good, "x"},
		"an event of no number":  {good, []any{map[string]any{"at": int64(1), "what": "made"}}},
	} {
		if _, err := call(t, m, "session.report", p...); err == nil {
			t.Errorf("%s: kept", name)
		}
	}
	for _, p := range [][]any{{"session.history", "none"}, {"session.rename", "none", "x"}, {"session.layout", "none", ""}} {
		if _, err := call(t, m, p[0].(string), p[1:]...); !errors.Is(err, store.ErrNoWorkSession) {
			t.Errorf("%v: %v", p, err)
		}
	}
	if err := module.CheckCodes(m); err != nil {
		t.Error(err)
	}
}
