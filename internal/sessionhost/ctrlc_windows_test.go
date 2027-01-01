package sessionhost

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/proctree"
	"github.com/yongjohnlee80/golib/tui/pty"
)

// TestMain is a host's process too, when it is started with -- and a state folder and an id, as on Unix
// (start_unix_test.go), and a program that runs until Ctrl+C.
func TestMain(m *testing.M) {
	if os.Getenv("SESSIONHOST_UNTIL_CTRLC") != "" {
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		fmt.Println("it runs")
		select {
		case <-c:
			os.Exit(5)
		case <-time.After(time.Minute):
			os.Exit(6)
		}
	}
	crew.ProcMade = proctree.Made // how AutoDoc names a process here
	flag.Parse()
	if a := flag.Args(); len(a) == 2 {
		o := Options{Session: a[1], Product: "autodoc", start: func(c pty.Cmd) (program, error) { return pty.Start(c) }}
		if err := Run(context.Background(), a[0], o, os.Stdout); err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestCtrlCStopsAProgramInASession: a program in a terminal of a host that was started as a window starts
// it, detached, gets the Ctrl+C that is typed there: started by the host itself, and by a shell in between,
// which lives on.
func TestCtrlCStopsAProgramInASession(t *testing.T) {
	dir := t.TempDir()
	l := Launch{Exe: os.Args[0], Args: []string{"--", dir, "abc1"}, StateDir: dir, Session: "abc1", Product: "autodoc"}
	if err := Start(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	w, err := Connect(t.Context(), dir, "abc1", "autodoc", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		w.End()
		for i := 0; i < 1000 && Runs(context.Background(), dir, "abc1"); i++ { // it works in dir, which has to go
			time.Sleep(10 * time.Millisecond)
		}
	})
	environ := append(os.Environ(), "SESSIONHOST_UNTIL_CTRLC=1")
	open := func(p Plan) (*Mirror, *watch) {
		t.Helper()
		p.Dir, p.Env, p.Rows, p.Cols = dir, environ, 20, 100
		m, err := w.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		return m, watching(m)
	}
	until := func(what string, seen *watch, ok func(string) bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !ok(seen.shows()); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: never seen; it shows %q", what, seen.shows())
			}
		}
	}
	runs := func(s string) bool { return strings.Contains(s, "it runs") }

	m, seen := open(Plan{Path: os.Args[0]})
	until("the program", seen, runs)
	if _, err := m.Write([]byte{3}); err != nil {
		t.Fatal(err)
	}
	ended := make(chan int, 1)
	go func() { code, _ := m.Wait(); ended <- code }()
	select {
	case code := <-ended:
		if code != 5 {
			t.Errorf("the program ended with %d, want 5: by Ctrl+C", code)
		}
	case <-time.After(20 * time.Second):
		t.Error("Ctrl+C didn't stop the program")
	}

	m, seen = open(Plan{Path: os.Getenv("ComSpec"), Args: []string{"/d", "/q", "/k", "prompt READY$G"}})
	until("the shell", seen, func(s string) bool { return strings.Contains(s, "READY>") })
	_, _ = m.Write([]byte("\"" + os.Args[0] + "\"\r"))
	until("the program in the shell", seen, runs)
	_, _ = m.Write([]byte{3})
	_, _ = m.Write([]byte("echo and the code is %errorlevel%\r"))
	until("the shell after Ctrl+C", seen, func(s string) bool { return strings.Contains(s, "the code is 5") })
}
