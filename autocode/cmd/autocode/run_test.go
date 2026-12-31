package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/app"
	tuicore "github.com/yongjohnlee80/golib/tui"
)

// asAutodoc, set, has this test binary be the installed autodoc.
const asAutodoc = "AUTOCODE_TEST_AS_AUTODOC"

func TestMain(m *testing.M) {
	if os.Getenv(asAutodoc) != "" {
		os.Exit(app.Main(context.Background(), os.Args[1:], app.Options{Version: "v0.0.0-test"}))
	}
	os.Exit(m.Run())
}

// daemon starts the installed autodoc's daemon, on folders of the test's own.
func daemon(t *testing.T) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ac") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	if runtime.GOOS == "windows" {
		sock = `\\.\pipe\` + filepath.Base(dir)
	}
	cfg := filepath.Join(dir, "config.toml")
	body := fmt.Sprintf("[server]\nsocket = %q\nstate_dir = %q\ndata_dir = %q\n", sock, filepath.Join(dir, "state"), filepath.Join(dir, "state"))
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(asAutodoc, "1")
	t.Setenv(app.EnvConfig, cfg)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	serve := exec.Command(exe, "--config", cfg, "--serve")
	serve.Stdout, serve.Stderr = &said, &said
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = serve.Process.Kill()
		_ = serve.Wait()
		if t.Failed() {
			t.Logf("the daemon said:\n%s", said.String())
		}
	})
}

// screen is AutoCode running on a terminal of the test's.
type screen struct {
	*tuicore.TestBackend
	t   *testing.T
	end func() // ends the run, once
}

func onScreen(t *testing.T, dir string) screen {
	t.Helper()
	o, err := options(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	b := tuicore.NewTestBackend(120, 36)
	o.Backend = b
	ctx, cancel := context.WithCancel(context.Background())
	var said bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- app.RunProduct(ctx, o, false, &said) }()
	end := sync.OnceFunc(func() {
		cancel()
		select {
		case code := <-done:
			if code != 0 {
				t.Errorf("ended with %d: %s", code, said.String())
			}
		case <-time.After(30 * time.Second):
			t.Error("it did not end with its context")
		}
	})
	t.Cleanup(end)
	return screen{b, t, end}
}

// firstRun answers Yes, Vim, to the question a first run asks, and waits until the answer is stored: a window
// ended before that asks again the next time. It is under a start page, and over anything else.
func (s screen) firstRun() {
	s.t.Helper()
	s.shows("Do you use Vim?")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyTab}, tuicore.KeyEvent{Code: tuicore.KeyEnter})
	s.lacks("Do you use Vim?")
	exe, err := os.Executable()
	if err != nil {
		s.t.Fatal(err)
	}
	var out []byte
	for end := time.Now().Add(60 * time.Second); !bytes.Contains(out, []byte("tui.editor.keymap")); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("the answer was not stored; the preferences: %s (%v)", out, err)
		}
		out, err = exec.Command(exe, "--call", "preference.list").CombinedOutput() // as the installed autodoc (daemon)
	}
}

func (s screen) keys(ks ...tuicore.KeyEvent) {
	s.t.Helper()
	for _, k := range ks {
		if err := s.Inject(k); err != nil {
			s.t.Fatal(err)
		}
	}
}

func (s screen) types(text string) {
	s.t.Helper()
	for _, r := range text {
		s.keys(tuicore.KeyEvent{Code: r, Text: string(r)})
	}
}

func (s screen) until(what string, ok func(string) bool) {
	s.t.Helper()
	for end := time.Now().Add(60 * time.Second); !ok(s.String()); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("no %s on the screen:\n%s", what, s.String())
		}
	}
}

func (s screen) shows(texts ...string) {
	s.t.Helper()
	for _, x := range texts {
		s.until(x, func(at string) bool { return strings.Contains(at, x) })
	}
}

func (s screen) lacks(x string) {
	s.t.Helper()
	s.until("end of "+x, func(at string) bool { return !strings.Contains(at, x) })
}

func write(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestAProjectOnScreen: the window opens on the project's folder with its tree, the next run on it again, whose top level
// follows the disk, a folder opened under it staying open.
func TestAProjectOnScreen(t *testing.T) {
	home(t)
	daemon(t)
	dir := filepath.Join(t.TempDir(), "myproj")
	write(t, filepath.Join(dir, "sub", "inner.txt"))
	write(t, filepath.Join(dir, "bee.txt"))
	write(t, filepath.Join(dir, ".git", "HEAD"))
	s := onScreen(t, dir)
	s.firstRun()
	s.shows("myproj/", "sub/", "bee.txt")
	s.end()
	s = onScreen(t, "")                                            // the project last opened
	s.shows("AutoCode dev", string(filepath.Separator)+"autocode") // About, as AutoDoc opens it at a start
	if strings.Contains(s.String(), "(log:") {
		t.Errorf("About names a log there is none of:\n%s", s.String())
	}
	s.keys(tuicore.KeyEvent{Code: 'q', Text: "q"})
	s.shows("myproj/", "sub/", "bee.txt")
	s.lacks("inner.txt")
	s.lacks("AutoCode dev")
	s.keys(tuicore.KeyEvent{Code: 'h', Mods: tuicore.ModCtrl}, tuicore.KeyEvent{Code: tuicore.KeyDown}, tuicore.KeyEvent{Code: tuicore.KeyEnter})
	s.shows("inner.txt")
	if strings.Contains(s.String(), ".git") {
		t.Errorf(".git is in the tree:\n%s", s.String())
	}
	write(t, filepath.Join(dir, "late.txt"))
	s.shows("late.txt")
	if err := os.Remove(filepath.Join(dir, "bee.txt")); err != nil {
		t.Fatal(err)
	}
	s.lacks("bee.txt")
	s.shows("inner.txt") // the folder opened stays open as the one above it is read again
}

// TestTheStartPage: with no project opened yet the window opens on the start page; a folder typed
// there is the project.
func TestTheStartPage(t *testing.T) {
	home(t)
	daemon(t)
	dir := filepath.Join(t.TempDir(), "typed")
	write(t, filepath.Join(dir, "only.txt"))
	s := onScreen(t, "")
	s.shows("open a project")
	s.types(dir)
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEnter})
	s.firstRun()
	s.shows("typed/", "only.txt")
}
