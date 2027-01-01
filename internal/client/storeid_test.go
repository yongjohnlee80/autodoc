package client

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/server/rpc/msgpackrpc"

	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/internal/endpoint"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// daemonSaying is a daemon of this build's protocol at sock whose hello says storeID ("" leaves
// store_id out).
func daemonSaying(t *testing.T, sock, storeID string) {
	t.Helper()
	ln, err := ipc.Listen(sock, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := golibrpc.New(msgpackrpc.New(nil), golibrpc.WithListener(ln))
	srv.Handle("sys.hello", func(context.Context, *golibrpc.Request) (any, error) {
		reply := map[string]any{"protocol": rpc.Protocol, "server_protocol": rpc.Protocol, "min_protocol": rpc.MinProtocol, "version": "v"}
		if storeID != "" {
			reply["store_id"] = storeID
		}
		return reply, nil
	})
	done := make(chan struct{})
	go func() { _ = srv.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

// TestADaemonThatSaysNoStoreIsRefused: a session for a store refuses a daemon whose hello, at a
// protocol that says store_id, leaves it out, rather than take it for the store's; the same daemon
// saying the store's id is connected to.
func TestADaemonThatSaysNoStoreIsRefused(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "autodoc.db")
	db, err := store.Open(t.Context(), storePath)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	id, err := store.Identity(storePath)
	if err != nil {
		t.Fatal(err)
	}
	// the connections' time alone: making a store runs every script, which a slow disk takes long over
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	daemonSaying(t, sock, "")
	s := NewSession(sock, nil).As(rpc.CLIName).ForStore(sock, storePath)
	if err := s.Connect(ctx); !errors.Is(err, endpoint.ErrNoStoreID) {
		s.Close()
		t.Fatalf("a daemon saying no store: %v, want ErrNoStoreID", err)
	}

	sock = ipc.ScratchAddr(shortDir(t), "s.sock")
	daemonSaying(t, sock, id)
	s = NewSession(sock, nil).As(rpc.CLIName).ForStore(sock, storePath)
	if err := s.Connect(ctx); err != nil {
		t.Fatalf("the store's daemon: %v", err)
	}
	s.Close()
}

// TestASessionSaysTheStoreItsHelloNamed: before Connect a session names no store and the address it
// was given; connected, StoreID is the store_id the daemon's hello said and Address where it
// dialled; a daemon whose hello says none leaves it "".
func TestASessionSaysTheStoreItsHelloNamed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sock := ipc.ScratchAddr(shortDir(t), "s.sock")
	daemonSaying(t, sock, "store-1")
	s := NewSession(sock, nil).As(rpc.CLIName)
	if id := s.StoreID(); id != "" {
		t.Fatalf("before Connect: StoreID %q, want \"\"", id)
	}
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	if id, addr := s.StoreID(), s.Address(); id != "store-1" || addr != sock {
		s.Close()
		t.Fatalf("connected: StoreID %q, Address %q; want store-1, %s", id, addr, sock)
	}
	s.Close()

	sock = ipc.ScratchAddr(shortDir(t), "s.sock")
	daemonSaying(t, sock, "")
	s = NewSession(sock, nil).As(rpc.CLIName)
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if id := s.StoreID(); id != "" {
		t.Fatalf("a hello saying no store: StoreID %q, want \"\"", id)
	}
}
