package rpc

import (
	"context"
	"testing"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
)

// known is a workspace that has a UID, as a daemon with a store serves it.
type known struct {
	Workspace
	uid string
}

func (k known) ID() int64   { return 1 }
func (k known) UID() string { return k.uid }

// served serves one workspace, by its name.
type servedAs struct {
	Workspaces
	w Workspace
}

func (s servedAs) Get(name string) (Workspace, bool) { return s.w, name == s.w.Name() }

// TestADocumentIsOfTheWorkspaceMeant: the documents' verbs take the UID of the workspace they are meant for.
// With its own they serve, and with none; with another's, or where the workspace has none, they refuse it as
// no such workspace, and the file is as it was.
func TestADocumentIsOfTheWorkspaceMeant(t *testing.T) {
	r := serve(t)
	cli := r.dial(true)
	call(t, cli, "doc.write", "kb", "a.md", []byte("a\n"), "")
	plain, ok := r.srv.workspaces.Get("kb")
	if !ok {
		t.Fatal("kb is not served")
	}
	refused := func(what, verb string, params ...any) {
		t.Helper()
		_, err := cli.Call(context.Background(), verb, params...)
		if re, ok := err.(*golibrpc.Error); !ok || re.Code != CodeNoSuchWorkspace {
			t.Errorf("%s: %s answered %v, want no such workspace", what, verb, err)
		}
	}
	version := func() string { return call(t, cli, "doc.read", "kb", "a.md").(map[string]any)["version"].(string) }
	refused("a workspace with no UID", "doc.read", "kb", "a.md", "u1")
	r.srv.workspaces = servedAs{r.srv.workspaces, known{plain, "u1"}}
	was := version()
	for _, raw := range []string{"", "_raw"} {
		refused("another's UID", "doc.read"+raw, "kb", "a.md", "u2")
		refused("another's UID", "doc.write"+raw, "kb", "a.md", []byte("b\n"), was, "u2")
		refused("another's UID, a new file", "doc.write"+raw, "kb", "new.html", []byte("b\n"), "", "u2")
	}
	if now := version(); now != was {
		t.Errorf("the refused writes took the file from %s to %s", was, now)
	}
	if _, err := cli.Call(context.Background(), "doc.read_raw", "kb", "new.html"); err == nil {
		t.Error("a refused write made its file")
	}
	call(t, cli, "doc.read", "kb", "a.md", "u1")
	call(t, cli, "doc.write", "kb", "a.md", []byte("b\n"), was, "u1")
	if version() == was {
		t.Error("the write by its own UID did not land")
	}
}
