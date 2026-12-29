package tui

import (
	"context"
	"errors"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	tuicore "github.com/yongjohnlee80/golib/tui"
)

// stackAsked is an error that keeps the stack of each errors.As that reaches it.
type stackAsked struct{ stacks []string }

func (e *stackAsked) Error() string { return "the backend's own" }

func (e *stackAsked) As(any) bool {
	e.stacks = append(e.stacks, string(debug.Stack()))
	return false
}

// stopErrBackend is a test backend whose Stop answers err, which Run's error then holds.
type stopErrBackend struct {
	*tuicore.TestBackend
	err error
}

func (b stopErrBackend) Stop() error { return errors.Join(b.TestBackend.Stop(), b.err) }

// TestTheLoopHasStackRoom: the program's loop, as Run runs it, is under withStackRoom, with 64 KB
// left that need no larger stack, collections or not; a command there that reads through a nil pointer is contained, the
// loop going on; and what keeps the unsaved work after the loop (ended) is under it too.
func TestTheLoopHasStackRoom(t *testing.T) {
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	dir := t.TempDir()
	asked := &stackAsked{}
	backend := stopErrBackend{tuicore.NewTestBackend(100, 30), asked}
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
		t.Fatalf("the loop does not run under withStackRoom:\n%s", s) // before the fault below: on Windows it could end the binary
	}
	for range 6 { // each may halve a stack little of which is in use: the frame, held, is in use
		loop("a collection", func() string { runtime.GC(); return "" })
	}
	if loop("the room", func() string {
		if movesFor64KB() {
			return "moved"
		}
		return ""
	}) != "" {
		t.Fatal("64 KB more on the loop needed a larger stack")
	}
	h.p.Post(func() {
		var b *openBuffer
		b.n++
	})
	loop("after the fault", func() string { return "" })
	if logs := crashLogs(t, dir); len(logs) != 1 || !strings.Contains(logs[0], "nil pointer dereference") || !strings.Contains(logs[0], "ended:   no") {
		t.Errorf("the crash logs: %q", logs)
	}
	if err := stop(); !errors.Is(err, asked) {
		t.Fatalf("Run: %v, without the backend's error", err)
	}
	// ended looks for a panic in Run's error with errors.As, which reaches the backend's
	in := slices.IndexFunc(asked.stacks, func(s string) bool { return strings.Contains(s, "tui.(*Host).ended(") })
	if in < 0 || !strings.Contains(asked.stacks[in], "tui.withStackRoom(") {
		t.Errorf("ended does not run under withStackRoom: %q", asked.stacks)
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
