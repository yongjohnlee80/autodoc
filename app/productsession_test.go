package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui"
	tuicore "github.com/yongjohnlee80/golib/tui"
)

// TestAnotherProgramHasASession: a program with sessions starts its own binary for one, in its own state
// folder, and that process goes on without the window. A second window is given the session it names, and
// starts no other.
func TestAnotherProgramHasASession(t *testing.T) {
	t.Setenv("AUTODOC_TEST_MAIN", "1")
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfg := writeConfig(t, sock, filepath.Join(dir, "state"), "")
	start(t, cfg, sock)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := &tui.Product{Name: "standin", Title: "Stand-in", Autodoc: exe, AutodocConfig: cfg, Sessions: true,
		ConfigDir: filepath.Join(dir, "own"), StateDir: filepath.Join(dir, "st")}
	window := func(session string) {
		t.Helper()
		backend := tuicore.NewTestBackend(100, 30)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var said bytes.Buffer
		done := make(chan int, 1)
		go func() {
			done <- RunProduct(ctx, tui.LaunchOptions{Product: p, Session: session, Layout: []byte(productLayout), Backend: backend}, false, &said)
		}()
		for end := time.Now().Add(60 * time.Second); !strings.Contains(backend.String(), "a program of its own"); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("the program has not drawn its layout:\n%s", backend.String())
			}
		}
		cancel()
		select {
		case code := <-done:
			if code != 0 {
				t.Fatalf("ended with %d: %s", code, said.String())
			}
		case <-time.After(30 * time.Second):
			t.Fatal("the program did not end with its context")
		}
	}
	var ids []string
	live := func() []string {
		t.Helper()
		socks, err := filepath.Glob(filepath.Join(sessionhost.Folder(p.StateDir), "*.log"))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range socks {
			if id := strings.TrimSuffix(filepath.Base(s), ".log"); sessionhost.Runs(context.Background(), p.StateDir, id) {
				out = append(out, id)
			}
		}
		return out
	}
	t.Cleanup(func() {
		for _, id := range live() {
			_ = sessionhost.End(context.Background(), p.StateDir, id)
		}
	})
	window("")
	if ids = live(); len(ids) != 1 {
		t.Fatalf("after the window, the sessions that run are %v; want one", ids)
	}
	window(ids[0])
	if now := live(); len(now) != 1 || now[0] != ids[0] {
		t.Errorf("after a window on %v, there are %v", ids, now)
	}
}

// TestASessionsProcessIsAskedFor by its flag, first, and with all that it needs.
func TestASessionsProcessIsAskedFor(t *testing.T) {
	for _, c := range []struct {
		args []string
		code int
		ran  bool
	}{
		{nil, 0, false},
		{[]string{"folder", tui.SessionHostFlag, "x"}, 0, false},
		{[]string{tui.SessionHostFlag, "x"}, 2, true},
		{[]string{tui.SessionHostFlag, "NO ID", tui.SessionStateFlag, t.TempDir(), tui.SessionAutodocFlag, "/no/autodoc"}, 1, true},
	} {
		var said bytes.Buffer
		if code, ran := ProductSession(context.Background(), "standin", c.args, &said); code != c.code || ran != c.ran || ran == (said.Len() == 0) {
			t.Errorf("%q: %d, %v, %q", c.args, code, ran, said.String())
		}
	}
}
