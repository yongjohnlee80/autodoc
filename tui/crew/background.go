package crew

import (
	"context"
	"sync"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE CREW WITH NO WINDOW (docs/decisions/sessions.md#while-no-window-is-there).
//
// A session's own process hosts its agents when no window is attached: it holds their scope and hands
// them the tasks assigned to them. It does so with this package's code, the window's, over a core that
// shows nothing: so an agent is told the same, by the same rules, whoever tells it. It types nothing into
// an agent, and takes no part in the fallback, whose notices are a user's: there is none here to tell.

// Quarters is what the background needs of the session's process.
type Quarters interface {
	// Call is a daemon call as the session's: a crew verb's run token and epoch are put there.
	Call(ctx context.Context, verb string, params ...any) (any, error)
	StoreID() string
	DaemonAddress() string
}

// NOTE: can't announce: the background follows no event stream, so the assignments are read this
// often; a window, which follows it, reads them as they are made.
const backgroundPoll = 15 * time.Second

// Background serves the agents of scope until ctx ends, and returns once what it had begun is done:
// dir is the window's agents' folder, whose records of what was read both keep.
func Background(ctx context.Context, q Quarters, scope, dir string) {
	b := &background{q: q, scope: scope, ctx: ctx, work: make(chan func(), 1024), quiet: make(chan struct{})}
	b.host = NewHost(b, procenv.Env{}, dir, HostHooks{})
	b.host.offered = true // mail that a closed window left is the user's to decide on
	b.do(b.host.Connected)
	var poll func()
	poll = func() {
		b.host.todos.poll()
		b.After(backgroundPoll, poll)
	}
	b.After(backgroundPoll, poll)
	for {
		select {
		case fn := <-b.work:
			fn()
			b.done()
		case <-b.quiet:
			return
		}
	}
}

// background is a crewCore with a loop and nothing to show.
type background struct {
	q     Quarters
	scope string
	host  *CrewHost
	ctx   context.Context
	work  chan func() // the loop's

	mu    sync.Mutex
	busy  int           // what is on the loop, or on its way to it
	quiet chan struct{} // closed once ctx has ended and nothing is
	over  bool
}

// do runs fn on the loop.
func (b *background) do(fn func()) {
	b.mu.Lock()
	b.busy++
	b.mu.Unlock()
	b.work <- fn
}

func (b *background) done() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy--
	if b.busy == 0 && b.ctx.Err() != nil && !b.over {
		b.over = true
		close(b.quiet)
	}
}

func (b *background) Go(work func(context.Context) any, then func(any)) {
	b.mu.Lock()
	b.busy++
	b.mu.Unlock()
	go func() {
		v := work(context.WithoutCancel(b.ctx)) // begun is done: each call is bounded by the session's process
		b.do(func() { then(v) })
		b.done()
	}()
}

// After is dropped when ctx ends: nothing new is begun then.
func (b *background) After(d time.Duration, fn func()) {
	b.mu.Lock()
	b.busy++
	b.mu.Unlock()
	go func() {
		defer b.done()
		select {
		// NOTE: a timer is what is asked for
		case <-time.After(d):
			if b.ctx.Err() == nil {
				b.do(fn)
			}
		case <-b.ctx.Done():
		}
	}()
}

func (b *background) Call(ctx context.Context, verb string, params ...any) (any, error) {
	return b.q.Call(ctx, verb, params...)
}

func (b *background) Notify(string)                  {} // the window that comes reads it in the inbox
func (b *background) Tr(id string) string            { return id }
func (b *background) Trf(id string, _ ...any) string { return id }
func (b *background) DaemonAddress() string          { return b.q.DaemonAddress() }
func (b *background) StoreID() string                { return b.q.StoreID() }
func (b *background) AskWhenFree(feature.Question)   {}
func (b *background) SessionScope() string           { return b.scope }
func (b *background) SessionGoesOn() bool            { return true }
func (b *background) SessionLost() bool              { return false } // it finishes what it began, beside a window too
func (b *background) SessionSays(error) bool         { return true }
