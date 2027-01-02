package client

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// TestAProcessThatMayNotConnectIsToldSo: one in a sandbox with no network (played:
// ipc.PlayNotAllowed) is told that at once, whichever way it finds its daemon. It starts none, as if
// none ran, for it could reach that no better.
func TestAProcessThatMayNotConnectIsToldSo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	daemonSaying(t, sock, "")
	spawned := false
	f := &finder{answers: []Found{found(sock, "run-a", testStore)}}
	for what, s := range map[string]*Session{
		"by its address": NewSession(sock, func() (string, error) { spawned = true; return "", nil }).As(rpc.CLIName),
		"by a finder":    foundSession(t, f.find, 10*time.Second),
	} {
		restore := ipc.PlayNotAllowed()
		began := time.Now()
		err := s.Connect(ctx)
		took := time.Since(began)
		restore()
		if !errors.Is(err, ipc.ErrNotAllowed) || !strings.Contains(err.Error(), "sandbox") || took > time.Second || spawned {
			t.Errorf("%s: %v after %s, spawned %v; want to be told at once", what, err, took, spawned)
		}
		s.Close()
	}
	s := NewSession(sock, nil).As(rpc.CLIName)
	if err := s.Connect(ctx); err != nil {
		t.Errorf("outside of it: %v", err)
	}
	s.Close()
}

// TestASessionRefusesAnotherUsersDaemon: a session whose socket another user's process listens on
// (played: ipc.PlayUser) is refused with ErrOtherUser, at once rather than after the probe
// window, and spawns nothing; the control, the same daemon as this user's, is connected to.
func TestASessionRefusesAnotherUsersDaemon(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no peer credentials on " + runtime.GOOS)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	daemonSaying(t, sock, "")

	restore := ipc.PlayUser(os.Getuid() + 1)
	defer restore()
	spawned := false
	s := NewSession(sock, func() (string, error) { spawned = true; return "", nil }).As(rpc.CLIName)
	began := time.Now()
	if err := s.Connect(ctx); !errors.Is(err, ipc.ErrOtherUser) {
		s.Close()
		t.Fatalf("another user's daemon: %v, want ErrOtherUser", err)
	}
	if took := time.Since(began); took > time.Second || spawned {
		t.Errorf("the refusal took %s, spawned %v; want it at once, and no spawn", took, spawned)
	}

	restore()
	if err := s.Connect(ctx); err != nil {
		t.Fatalf("this user's daemon: %v", err)
	}
	s.Close()
}
