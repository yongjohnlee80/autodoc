package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/workspace"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// TestARenameLeavesAnEarlierViewItsName: rpc reads a served workspace through a view; a rename
// gives it a new one, so a request that already held the workspace keeps the name it began with,
// while the workspace is served under the new name with the same indexer.
func TestARenameLeavesAnEarlierViewItsName(t *testing.T) {
	m, _ := open(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.md"), []byte("# A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Add(context.Background(), workspace.Spec{Name: "a", Root: root}); err != nil {
		t.Fatal(err)
	}
	before, _ := m.Get("a")
	if err := m.Rename(context.Background(), "a", "b"); err != nil {
		t.Fatal(err)
	}
	after, ok := m.Get("b")
	if !ok || after.Name() != "b" || before.Name() != "a" || after.Index() != before.Index() {
		t.Fatalf("after the rename: %v %q, the earlier view %q, one indexer %v", ok, after.Name(), before.Name(), after.Index() == before.Index())
	}
	if _, _, ok := after.EmbeddingQueue(); !ok {
		t.Error("a served workspace has no place in the queue")
	}
	if _, ok := after.Following(); !ok {
		t.Error("a served workspace has no follower")
	}
	if _, ok := after.Databases(); !ok {
		t.Error("a served workspace keeps no databases")
	}
	if _, _, ok := after.FrontmatterSchema(); !ok {
		t.Error("a served workspace keeps no schema")
	}
	if after.SectionTokens() != store.SectionTokensDefault || after.EmbeddingPolicy() == "" {
		t.Errorf("settings %d %q", after.SectionTokens(), after.EmbeddingPolicy())
	}
	after.Searched()
}

// TestAWorkspaceNotOpenedAnswersOnlyWhatItIs: one whose root could not be opened answers its name,
// root, patterns and error, and keeps nothing else.
func TestAWorkspaceNotOpenedAnswersOnlyWhatItIs(t *testing.T) {
	m, _ := open(t)
	s := m.serve(1, "", workspace.Spec{Name: "gone", Root: filepath.Join(t.TempDir(), "missing"), Include: []string{"**/*.md"}})
	w := s.view
	if w.Name() != "gone" || w.Err() == nil || w.Index() != nil || w.Docs() != nil || len(w.Include()) != 1 || w.Exclude() != nil {
		t.Fatalf("not opened: %q %v %v %v %v %v", w.Name(), w.Err(), w.Index(), w.Docs(), w.Include(), w.Exclude())
	}
	_, following := w.Following()
	_, _, queued := w.EmbeddingQueue()
	_, _, schema := w.FrontmatterSchema()
	_, dbs := w.Databases()
	if following || queued || schema || dbs || w.Warming() != nil || w.TextExtensions() != nil || w.TextCollisions() != nil ||
		w.SectionTokens() != 0 || w.EmbeddingPolicy() != "" || w.Provider().Override != "" {
		t.Errorf("a workspace not opened answered more than what it is")
	}
	w.Searched() // a no-op
	if w.Root() == "" {
		t.Error("no root")
	}
}

// TestAWorkspacesUIDIsItsOwn: every workspace that is served, one that could not be opened included,
// answers the UID the store made for it. It keeps it over a rename, a new root and patterns, and a
// restart, and the next workspace has another, though the store gives it the same number.
func TestAWorkspacesUIDIsItsOwn(t *testing.T) {
	ctx := context.Background()
	m, db := open(t)
	spec := func(name string) workspace.Spec {
		return workspace.Spec{Name: name, Root: t.TempDir(), Include: []string{"**/*.md"}}
	}
	who := func(m *Workspaces, name string) (int64, string) {
		t.Helper()
		w, ok := m.Get(name)
		if !ok {
			t.Fatalf("%s is not served", name)
		}
		v := w.(interface {
			ID() int64
			UID() string
		})
		return v.ID(), v.UID()
	}
	for _, n := range []string{"ka", "kb"} {
		if _, err := m.Add(ctx, spec(n)); err != nil {
			t.Fatal(err)
		}
	}
	_, a := who(m, "ka")
	id, b := who(m, "kb")
	if a == "" || b == "" || a == b {
		t.Fatalf("the UIDs are %q and %q", a, b)
	}
	if err := m.Rename(ctx, "kb", "kc"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetPatterns(ctx, "kc", []string{"**/*.txt"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, now := who(m, "kc"); now != b {
		t.Errorf("renamed, and with other patterns: %q, want %q", now, b)
	}
	again := New(ctx, db, Options{Poll: 20 * time.Millisecond, BatchDelay: 5 * time.Millisecond})
	defer again.StopAll()
	m.StopAll()
	startFault = func(name string) error { return map[string]error{"ka": errors.New("not now")}[name] }
	defer func() { startFault = nil }()
	if err := again.OpenAll(); err != nil {
		t.Fatal(err)
	}
	if _, now := who(again, "kc"); now != b {
		t.Errorf("after a restart: %q, want %q", now, b)
	}
	if w, _ := again.Get("ka"); w.Err() == nil {
		t.Error("ka was to fail to open")
	}
	if _, now := who(again, "ka"); now != a {
		t.Errorf("one that could not be opened: %q, want %q", now, a)
	}
	if err := again.Remove(ctx, "kc"); err != nil {
		t.Fatal(err)
	}
	if _, err := again.Add(ctx, spec("kc")); err != nil {
		t.Fatal(err)
	}
	if next, now := who(again, "kc"); next != id || now == b || now == "" {
		t.Errorf("another of the same name: number %d, UID %q; the one before had %d and %q", next, now, id, b)
	}
}

// TestAChangeIsOfTheWorkspaceMeant: a call that says by its UID which workspace it means changes that one or
// none: a name that is another's by then is refused as nobody's.
func TestAChangeIsOfTheWorkspaceMeant(t *testing.T) {
	m, _ := open(t)
	root := t.TempDir()
	if _, err := m.Add(context.Background(), workspace.Spec{Name: "ka", Root: root, Include: []string{"**/*.md"}}); err != nil {
		t.Fatal(err)
	}
	w, _ := m.Get("ka")
	mine := workspace.Meant(context.Background(), w.(interface{ UID() string }).UID())
	files := []rpc.ScaffoldFile{{Path: "KB.md", Content: []byte("x\n")}}
	do := []func(ctx context.Context) error{
		func(ctx context.Context) error {
			return m.Configure(ctx, "ka", store.Changes{SectionTokens: ptr(256)})
		},
		func(ctx context.Context) error { _, err := m.Scaffold(ctx, "ka", files); return err },
		func(ctx context.Context) error { return m.Remove(ctx, "ka") },
	}
	for i, f := range do {
		if err := f(workspace.Meant(context.Background(), "another's")); !errors.Is(err, store.ErrNoWorkspace) {
			t.Errorf("call %d, meant for another: %v, want no such workspace", i, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "KB.md")); err == nil {
		t.Error("the refused scaffold wrote its file")
	}
	for i, f := range do {
		if err := f(mine); err != nil {
			t.Errorf("call %d, meant for it: %v", i, err)
		}
	}
}
