package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	"github.com/yongjohnlee80/autodoc/internal/ipc"
)

// varsrestart_test.go: every $KB_ROOT link resolves after a daemon restart, with nothing else
// happening (docs/decisions/todos.md#resolving-refs-in-every-document). The daemon is the real
// one: the todo manager, TodoRoots and the registry wired as serve.go wires them.

// linksOf are path's links in kb, from graph.links: each one's raw text and whether it resolved.
// None while the path is not indexed yet (graph.links answers not found).
func linksOf(t *testing.T, cli *golibrpc.Client, path string) []map[string]any {
	t.Helper()
	res, err := cli.Call(context.Background(), "graph.links", "kb", path)
	if err != nil {
		return nil
	}
	ls, _ := res.([]any)
	var out []map[string]any
	for _, l := range ls {
		out = append(out, l.(map[string]any))
	}
	return out
}

// unresolvedIn says which of paths' links in kb are unresolved, "" when every one resolved and
// each path has want[path] links.
func unresolvedIn(t *testing.T, cli *golibrpc.Client, want map[string]int) string {
	t.Helper()
	var bad []string
	for path, n := range want {
		ls := linksOf(t, cli, path)
		if len(ls) != n {
			bad = append(bad, fmt.Sprintf("%s has %d links, want %d", path, len(ls), n))
		}
		for _, l := range ls {
			if l["resolved"] != true {
				bad = append(bad, fmt.Sprintf("%s: %v (%v) unresolved", path, l["raw"], l["kind"]))
			}
		}
	}
	return strings.Join(bad, "; ")
}

// TestAfterARestartEveryWorkspaceVariableLinkResolves: a workspace stored before its daemon starts,
// a todo store in it with a task whose adr is $KB_ROOT/… to a document that exists, and a note with
// a $KB_ROOT relation and a $KB_ROOT Markdown link. After a restart, with no workspace added, no
// variable set and no variable file touched, graph.links answers every link resolved and
// graph.unresolved none, and index.status says the index's variables agree with workspace.vars'. A
// note written while the daemon was down, which the second daemon's first pass indexes, resolves
// too: that pass read KB_ROOT.
func TestAfterARestartEveryWorkspaceVariableLinkResolves(t *testing.T) {
	dir := short(t)
	state, sock := filepath.Join(dir, "state"), ipc.ScratchAddr(dir, "s.sock")
	kb := mustEval(t, t.TempDir())
	writeKB := func(p, s string) {
		t.Helper()
		full := filepath.Join(kb, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeKB("adrs/a.md", "# A\n")
	writeKB("notes/n.md", "---\nrelated: [$KB_ROOT/adrs/a.md]\n---\nSee [the ADR]($KB_ROOT/adrs/a.md).\n")
	cfg := writeConfig(t, sock, state, "", "kb="+kb)

	first := start(t, cfg, sock)
	cli := dial(t, sock)
	task := call(t, cli, "todos.add", "kb", map[string]any{"title": "Cite the ADR", "id": "cite",
		"adr": []any{filepath.Join(kb, "adrs", "a.md")}}).(map[string]any)
	taskPath := ".todo-list/" + task["path"].(string)
	src, err := os.ReadFile(filepath.Join(kb, filepath.FromSlash(taskPath)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "$KB_ROOT/adrs/a.md") {
		t.Fatalf("the task's adr is not written with $KB_ROOT: this cell would show nothing\n%s", src)
	}
	want := map[string]int{taskPath: 1, "notes/n.md": 2}
	eventually(t, "the first daemon resolves every link", func() bool { return unresolvedIn(t, cli, want) == "" })
	first.stop()

	// written while no daemon serves: the next one's first pass is the only one to index it
	writeKB("notes/later.md", "See [the ADR]($KB_ROOT/adrs/a.md).\n")
	want["notes/later.md"] = 1
	start(t, cfg, sock)
	cli = dial(t, sock)
	eventually(t, "the second daemon indexes the note written while it was down", func() bool {
		return len(linksOf(t, cli, "notes/later.md")) == 1
	})
	eventually(t, "the second daemon's index settles", func() bool {
		st := call(t, cli, "index.status", "kb").(map[string]any)
		return st["pending_jobs"] == int64(0)
	})
	if bad := unresolvedIn(t, cli, want); bad != "" {
		t.Errorf("after the restart: %s", bad)
	}
	un := call(t, cli, "graph.unresolved", "kb").(map[string]any)
	if un["count"] != int64(0) {
		t.Errorf("graph.unresolved after the restart: %v", un)
	}
	if st := call(t, cli, "index.status", "kb").(map[string]any); st["vars_disagree"] != nil {
		t.Errorf("index.status vars_disagree %v: the index's variables differ from workspace.vars'", st["vars_disagree"])
	}
}
