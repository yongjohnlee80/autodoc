package tui

import (
	"context"
	"errors"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"
	"unsafe"

	tuicore "github.com/yongjohnlee80/golib/tui"
)

// TestTheLoopHasStackRoom: the program's loop, as Run runs it, is under withStackRoom, with 64 KB
// left that need no larger stack; and a command there that reads through a nil pointer is contained,
// the loop going on.
func TestTheLoopHasStackRoom(t *testing.T) {
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	dir := t.TempDir()
	backend := tuicore.NewTestBackend(100, 30)
	h, err := New(NewSession(d.sock, nil), Options{Backend: backend, CrashDir: dir, seams: seamsFor(t),
		App: []tuicore.AppOption{tuicore.WithBackend(backend)}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.Run(ctx) }()
	stopped := false
	stop := func() error {
		stopped = true
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(daemonWait):
			return errors.New("the program did not stop")
		}
	}
	t.Cleanup(func() {
		if !stopped {
			_ = stop()
		}
	})
	loop := func(what string, read func() string) string {
		t.Helper()
		ch := make(chan string, 1)
		h.p.Post(func() { ch <- read() })
		select {
		case s := <-ch:
			return s
		case <-time.After(daemonWait):
			t.Fatalf("%s: the loop did not answer", what)
			return ""
		}
	}
	if s := loop("the stack", func() string { return string(debug.Stack()) }); !strings.Contains(s, "tui.withStackRoom(") {
		t.Errorf("the loop does not run under withStackRoom:\n%s", s)
	}
	if loop("the room", func() string {
		if movesFor64KB() {
			return "moved"
		}
		return ""
	}) != "" {
		t.Error("64 KB more on the loop needed a larger stack")
	}
	h.p.Post(func() {
		var b *openBuffer
		b.n++
	})
	loop("after the fault", func() string { return "" })
	if logs := crashLogs(t, dir); len(logs) != 1 || !strings.Contains(logs[0], "nil pointer dereference") || !strings.Contains(logs[0], "ended:   no") {
		t.Errorf("the crash logs: %q", logs)
	}
	if err := stop(); err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("Run: %v", err)
	}
}

// movesFor64KB says whether a call that takes 64 KB of stack moved this goroutine's: Go grows a
// stack by copying it elsewhere, so a variable on it changes address.
//
//go:noinline
func movesFor64KB() bool {
	var here byte
	before := uintptr(unsafe.Pointer(&here))
	take64KB()
	return uintptr(unsafe.Pointer(&here)) != before
}

//go:noinline
func take64KB() {
	var b [64 << 10]byte
	runtime.KeepAlive(&b)
}
