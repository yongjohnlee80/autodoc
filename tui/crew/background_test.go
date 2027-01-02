package crew

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

// quarters is a session's process as a test plays it: what its background asks of the daemon.
type quarters struct {
	mu    sync.Mutex
	asked []string
	hold  chan struct{} // the claim waits for it
	began chan struct{} // closed when the claim is asked
}

func (q *quarters) StoreID() string       { return "store-1" }
func (q *quarters) DaemonAddress() string { return "/run/d.sock" }
func (q *quarters) Call(_ context.Context, verb string, _ ...any) (any, error) {
	q.mu.Lock()
	q.asked = append(q.asked, verb)
	q.mu.Unlock()
	switch verb {
	case "crew.claim":
		close(q.began)
		<-q.hold
		return map[string]any{"epoch": int64(1)}, nil
	case "crew.renew":
		return map[string]any{}, nil
	case "crew.list":
		return []any{}, nil
	}
	return nil, errors.New("no verb " + verb)
}

// TestTheBackgroundHoldsTheScopeAndTypesNothing: a session with no window holds its agents' scope. It takes
// no part in the fallback, whose notices are a user's. What was begun as its time ended is done before it
// returns.
func TestTheBackgroundHoldsTheScopeAndTypesNothing(t *testing.T) {
	q := &quarters{hold: make(chan struct{}), began: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	over, dir := make(chan struct{}), t.TempDir()
	go func() { Background(ctx, q, "autodoc:s", dir); close(over) }()
	<-q.began
	cancel()
	select {
	case <-over:
		t.Fatal("it left its claim half made")
	case <-time.After(20 * time.Millisecond):
	}
	close(q.hold)
	select {
	case <-over:
	case <-time.After(10 * time.Second):
		t.Fatal("it goes on after its context")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if slices.Contains(q.asked, "mail.fallbacks") {
		t.Errorf("it asked %q: there is nobody to tell", q.asked)
	}
}

// TestTheBackgroundIsACoreWithNobodyToShowTo: what the window's code asks of its core, a session's process
// answers as the session's: it goes on, isn't lost, and has its daemon; what a user would be told goes
// nowhere. Something put off runs on its loop, unless its time has ended.
func TestTheBackgroundIsACoreWithNobodyToShowTo(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	b := &background{q: &quarters{}, scope: "autodoc:s", ctx: ctx, work: make(chan func(), 4), quiet: make(chan struct{})}
	var _ sessionScoped = b
	b.Notify("x")
	if b.SessionScope() != "autodoc:s" || !b.SessionGoesOn() || b.SessionLost() || !b.SessionSays(errors.New("x")) ||
		b.DaemonAddress() != "/run/d.sock" || b.StoreID() != "store-1" || b.Tr("id") != "id" || b.Trf("id", 1) != "id" {
		t.Error("it answers for another than its session")
	}
	ran := false
	b.After(time.Millisecond, func() { ran = true })
	select {
	case fn := <-b.work:
		fn()
		b.done()
	case <-time.After(10 * time.Second):
	}
	if !ran {
		t.Error("what was put off never ran")
	}
	b.After(time.Hour, func() { t.Error("begun after its end") })
	cancel()
	select {
	case <-b.quiet:
	case <-time.After(10 * time.Second):
		t.Error("it never comes to rest")
	}
}
