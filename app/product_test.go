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
	"github.com/yongjohnlee80/autodoc/tui"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	tuicore "github.com/yongjohnlee80/golib/tui"
)

// productLayout is a layout that is not AutoDoc's: a line of text, and what the host needs of one. It
// has none of the dialogs a first run opens.
const productLayout = `import tui 1.0
import autodoc 1.0
import autodoc.theme.dark 1.0
import autodoc.dialogs 1.0

Window {
    Text { text: "a program of its own"; Dock.edge: Tui.Top }
    Editor { id: editor }
    Confirm { id: confirm }
    Mismatch { id: mismatch }
}
`

// starter is a program's feature that says when the program has started.
type starter struct{ begun chan struct{} }

func (starter) Name() string                         { return "standin-starter" }
func (starter) State() map[string]any                { return nil }
func (starter) Commands() map[string]feature.Command { return nil }
func (s starter) Started()                           { close(s.begun) }

// TestAnotherProgramRunsTheUI: RunProduct runs the UI as another program, on the daemon the
// installed autodoc names, with a layout of its own and no workspace there. The installed autodoc is
// this test binary run as autodoc. It draws, connects, and ends with 0 when its context does. With
// no program named, and with one that cannot run, it ends with 1 and says why after its name.
func TestAnotherProgramRunsTheUI(t *testing.T) {
	t.Setenv("AUTODOC_TEST_MAIN", "1")
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfg := writeConfig(t, sock, filepath.Join(dir, "state"), "")
	d := start(t, cfg, sock)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	own := t.TempDir()
	p := &tui.Product{Name: "standin", Title: "Stand-in", Autodoc: exe, AutodocConfig: cfg,
		ConfigDir: filepath.Join(own, "config"), StateDir: filepath.Join(own, "state")}
	begun := make(chan struct{})
	p.Features = func(feature.Core) []feature.Feature { return []feature.Feature{starter{begun}} }
	backend := tuicore.NewTestBackend(100, 30)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var said bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- RunProduct(ctx, tui.LaunchOptions{Product: p, Version: "v1", Layout: []byte(productLayout), Backend: backend}, false, &said)
	}()
	deadline := time.Now().Add(60 * time.Second)
	for !strings.Contains(backend.String(), "a program of its own") {
		select {
		case code := <-done:
			t.Fatalf("the program ended with %d before it drew: %s", code, said.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the program has not drawn its layout:\n%s", backend.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	// told after the features before it: the first run's dialogs, had the layout any, are opened by then
	select {
	case <-begun:
	case code := <-done:
		t.Fatalf("the program ended with %d as it started: %s", code, said.String())
	case <-time.After(60 * time.Second):
		t.Fatal("the program never read its preferences from the daemon")
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 || said.Len() != 0 {
			t.Errorf("ended with %d, saying %q; want 0 and nothing", code, said.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the program did not end with its context")
	}
	if _, err := probeOn(d.sock); err != nil {
		t.Errorf("the daemon did not outlive the program: %v", err)
	}

	if code := RunProduct(context.Background(), tui.LaunchOptions{}, false, &said); code != 1 || !strings.Contains(said.String(), "no program is named") {
		t.Errorf("with no program: %d, %q", code, said.String())
	}
	said.Reset()
	short := []byte(strings.Replace(productLayout, "    Mismatch { id: mismatch }\n", "", 1))
	if code := RunProduct(context.Background(), tui.LaunchOptions{Product: p, Layout: short, Backend: tuicore.NewTestBackend(100, 30)}, false, &said); code != 1 || !strings.Contains(said.String(), "no dialog with id: mismatch") {
		t.Errorf("a layout without the mismatch dialog: %d, %q", code, said.String())
	}
	said.Reset()
	plain := []byte(strings.Replace(productLayout, "    Confirm { id: confirm }\n", "    Text { id: confirm; text: \"no dialog\" }\n", 1))
	if code := RunProduct(context.Background(), tui.LaunchOptions{Product: p, Layout: plain, Backend: tuicore.NewTestBackend(100, 30)}, false, &said); code != 1 || !strings.Contains(said.String(), "no dialog with id: confirm") {
		t.Errorf("a layout whose confirm is no dialog: %d, %q", code, said.String())
	}
	said.Reset()
	bad := *p
	bad.ConfigDir = "config"
	if code := RunProduct(context.Background(), tui.LaunchOptions{Product: &bad, Backend: backend}, false, &said); code != 1 || !strings.HasPrefix(said.String(), "standin: ConfigDir") {
		t.Errorf("a program that cannot run: %d, %q", code, said.String())
	}
}
