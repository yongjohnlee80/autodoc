//go:build unix

package sessionhost

import (
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/golib/tui/pty"
)

// TestMain is a host's process too, when it is started with -- and a state folder and an id.
func TestMain(m *testing.M) {
	flag.Parse()
	if a := flag.Args(); len(a) == 2 {
		_ = os.WriteFile(filepath.Join(a[0], "environ"), []byte(strings.Join(os.Environ(), "\n")), 0o600)
		o := Options{Session: a[1], Product: "autodoc", start: func(c pty.Cmd) (program, error) { return pty.Start(c) }}
		if err := Run(context.Background(), a[0], o, os.Stdout); err != nil {
			_, _ = io.WriteString(os.Stderr, err.Error())
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func launch(t *testing.T, id string) Launch {
	t.Helper()
	dir, err := os.MkdirTemp("", "sh") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return Launch{Exe: os.Args[0], Args: []string{"--", dir, id}, StateDir: dir, Session: id, Product: "autodoc"}
}

// systemdRun puts a systemd-run that does as script says before every other.
func systemdRun(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "systemd-run"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
}

// TestStart: a host in a scope of its own, or without one where systemd refuses; it has none of this
// process's secrets, works in a folder of its own, and leaves no socket when it ends.
func TestStart(t *testing.T) {
	for name, script := range map[string]string{
		"systemd":         `echo "$@" > "$HOME/asked"; while [ "$1" != -- ]; do shift; done; shift; exec "$@"`,
		"systemd refuses": `echo "Failed to connect to bus" >&2; exit 1`,
	} {
		t.Run(name, func(t *testing.T) {
			systemdRun(t, script)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("ANTHROPIC_API_KEY", "a secret")
			t.Setenv("AUTODOC_AGENT", "a secret")
			t.Setenv("LC_TIME", "C")
			l := launch(t, "abc1")
			shared := 0
			l.Shared = func(error) { shared++ }
			if err := Start(t.Context(), l); err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(logPath(l.StateDir, "abc1")); (name == "systemd") != (shared == 0) || (shared > 0) != strings.Contains(string(b), "memory group") {
				t.Errorf("told %d times that it has no scope of its own; the log says %q", shared, b)
			}
			if name == "systemd" {
				if b, _ := os.ReadFile(filepath.Join(home, "asked")); !strings.Contains(string(b), "--user --scope") || !strings.Contains(string(b), "--unit=autodoc-session-abc1 -- "+l.Exe) {
					t.Errorf("systemd was asked for %q", b)
				}
			}
			b, _ := os.ReadFile(filepath.Join(l.StateDir, "environ"))
			environ := strings.Split(string(b), "\n")
			if strings.Contains(string(b), "secret") || !slices.Contains(environ, "HOME="+home) || !slices.Contains(environ, "LC_TIME=C") {
				t.Errorf("the host's environment is %q", environ)
			}
			w, err := Connect(t.Context(), l.StateDir, "abc1", "autodoc", false, nil)
			if err != nil {
				t.Fatal(err)
			}
			m, err := w.Open(Plan{Path: "/bin/sh", Args: []string{"-c", "echo hello; exit 4"}, Dir: "/", Rows: 5, Cols: 40})
			if err != nil {
				t.Fatal(err)
			}
			seen := watching(m)
			if code, err := m.Wait(); code != 4 || err != nil {
				t.Errorf("the program ended with %d, %v", code, err)
			}
			<-seen.end
			if !strings.Contains(seen.shows(), "hello") {
				t.Errorf("it shows %q", seen.shows())
			}
			// a second host of the same session is refused, and the first goes on
			if err := Start(t.Context(), l); !errors.Is(err, ErrRuns) {
				t.Errorf("a second start: %v", err)
			}
			w.End()
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				if _, err := os.Stat(address(l.StateDir, "abc1")); errors.Is(err, os.ErrNotExist) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the socket is still there")
				}
			}
			if _, err := os.Stat(logPath(l.StateDir, "abc1")); err == nil && name == "systemd" {
				t.Error("an empty log is left")
			}
		})
	}
}

// TestAStartThatFails says why, with the host's own words, or that it never came up.
func TestAStartThatFails(t *testing.T) {
	systemdRun(t, "exit 1")
	l := launch(t, "abc1")
	l.Exe, l.Args = "/bin/sh", []string{"-c", "echo no room >&2; exit 3"}
	if err := Start(t.Context(), l); err == nil || !strings.Contains(err.Error(), "no room") {
		t.Errorf("it says %v", err)
	}
	l.Args = []string{"-c", "echo no more >&2; exit 3"}
	if err := Start(t.Context(), l); err == nil || strings.Contains(err.Error(), "no room") || !strings.Contains(err.Error(), "no more") {
		t.Errorf("the second time it says %v", err)
	}
	if b, _ := os.ReadFile(logPath(l.StateDir, l.Session)); !strings.Contains(string(b), "no room") {
		t.Errorf("a start wiped the log: %q", b)
	}
	l.Args = []string{"-c", "exec sleep 100"}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := Start(ctx, l); err == nil {
		t.Error("a host that says nothing is taken for started")
	}
	for _, id := range []string{"", "../x", "A", "a b", strings.Repeat("a", 33)} {
		l.Session = id
		if err := Start(t.Context(), l); err == nil {
			t.Errorf("%q is taken for a session's id", id)
		}
		if _, err := Connect(t.Context(), l.StateDir, id, "autodoc", false, nil); err == nil {
			t.Errorf("%q is connected to", id)
		}
	}
}

// flaky is a listener that fails a few times, as one does that has no file handles left.
type flaky struct {
	net.Listener
	fails int
}

func (l *flaky) Accept() (net.Conn, error) {
	if l.fails > 0 {
		l.fails--
		return nil, errors.New("too many open files")
	}
	return l.Listener.Accept()
}

// TestAHostWithoutFileHandles keeps its programs, and takes a window once it has some again.
func TestAHostWithoutFileHandles(t *testing.T) {
	h := New(Options{Session: "s", Product: "autodoc"})
	addr := filepath.Join(t.TempDir(), "s")
	ln, err := net.Listen("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	over := make(chan error, 1)
	go func() { over <- h.Serve(&flaky{Listener: ln, fails: 3}) }()
	c, err := net.Dial("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	w, err := Attach(c, "autodoc", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	w.End()
	if err := <-over; err != nil {
		t.Errorf("the host ended with %v", err)
	}
}
