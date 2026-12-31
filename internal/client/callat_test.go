package client

import (
	"errors"
	"testing"

	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// TestACallForAGenerationReachesThatConnectionOrNone: a call decided on one connection and made
// after a reconnect is not made: the replacement is sent nothing. At the generation there is, it is
// a call as any. A call already under way when the session connects again stays on the connection
// it was made on. sys.shutdown stands for a write: the daemon counts what reaches it.
func TestACallForAGenerationReachesThatConnectionOrNone(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	a := startRun(t, sock, rpc.Protocol, "run-a")
	s := NewSession(sock, nil)
	t.Cleanup(s.Close)
	ctx := within(t)
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	gen := s.Gen()
	if _, err := s.CallAt(ctx, gen+1, "sys.shutdown"); !errors.Is(err, ErrGenerationMoved) || a.shutdowns.Load() != 0 {
		t.Fatalf("a call for a generation not reached: %v, %d sent; want ErrGenerationMoved and none", err, a.shutdowns.Load())
	}
	a.end()
	b := startRun(t, sock, rpc.Protocol, "run-b")
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CallAt(ctx, gen, "sys.shutdown"); !errors.Is(err, ErrGenerationMoved) || b.shutdowns.Load() != 0 {
		t.Fatalf("a call for the connection before: %v, %d sent to the replacement; want ErrGenerationMoved and none", err, b.shutdowns.Load())
	}

	// the session connects again between the check and the send
	second := s.Gen()
	s.SetBeforeCall(func(string, []any) {
		s.SetBeforeCall(nil)
		b.end()
		c := startRun(t, sock, rpc.Protocol, "run-c")
		if err := s.Connect(ctx); err != nil {
			t.Error(err)
		}
		t.Cleanup(func() {
			if n := c.shutdowns.Load(); n != 0 {
				t.Errorf("the replacement was sent %d calls decided on the connection before it, want none", n)
			}
		})
	})
	if _, err := s.CallAt(ctx, second, "sys.shutdown"); err == nil {
		t.Error("a call on a connection that has ended answered")
	}
	s.Close()
	if _, err := s.CallAt(ctx, s.Gen(), "sys.shutdown"); !errors.Is(err, errNotConnected) {
		t.Errorf("a call with no connection: %v, want errNotConnected", err)
	}
}

// TestACallForAStoreReachesItsDaemonOrNone: a daemon of another store is sent nothing.
func TestACallForAStoreReachesItsDaemonOrNone(t *testing.T) {
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	a := startRun(t, sock, rpc.Protocol, "run-a")
	s := NewSession(sock, nil)
	t.Cleanup(s.Close)
	ctx := within(t)
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CallStore(ctx, s.StoreID()+"x", "sys.shutdown"); !errors.Is(err, ErrOtherStore) || a.shutdowns.Load() != 0 {
		t.Errorf("for another store: %v, %d sent", err, a.shutdowns.Load())
	}
	if _, err := s.CallStore(ctx, s.StoreID(), "sys.shutdown"); err != nil || a.shutdowns.Load() != 1 {
		t.Errorf("for its own: %v, %d sent", err, a.shutdowns.Load())
	}
	s.Close()
	if _, err := s.CallStore(ctx, s.StoreID(), "sys.shutdown"); !errors.Is(err, errNotConnected) {
		t.Errorf("with no connection: %v", err)
	}
}
