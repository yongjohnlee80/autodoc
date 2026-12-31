package crew

import (
	"context"
	"errors"
	"sync"
	"time"

	corecrew "github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE CREW WITH NO WINDOW (docs/decisions/sessions.md#while-no-window-is-there).
//
// A session's own process hosts its agents when no window is attached: it takes the crew's fallback
// jobs and the tasks assigned to them. It does so with this package's code, the window's, over a core
// that shows nothing: so an agent is told the same, by the same rules, whoever tells it.

// Quarters is what the background needs of the session's process.
type Quarters interface {
	// Call is a daemon call as the session's: a crew verb's run token and epoch are put there.
	Call(ctx context.Context, verb string, params ...any) (any, error)
	StoreID() string
	DaemonAddress() string
	// Paste types text into codename's terminal as one bracketed paste, if its program takes one.
	Paste(codename, text string) error
	// Enter presses Enter there.
	Enter(codename string) error
}

const (
	// NOTE: can't announce: the background follows no event stream, so the assignments are read this
	// often; a window, which follows it, reads them as they are made.
	backgroundPoll = 15 * time.Second
	// backgroundEnter is how long after the paste its Enter follows, as a window's does.
	backgroundEnter = 60 * time.Millisecond
)

// Background serves the agents of scope until ctx ends, and returns once what it had begun is done:
// a job that was handed out is typed and reported, though a window came meanwhile. dir is the
// window's agents' folder, whose records of what was typed and read both keep.
func Background(ctx context.Context, q Quarters, scope, dir string) {
	b := &background{q: q, scope: scope, ctx: ctx, work: make(chan func(), 1024), quiet: make(chan struct{})}
	b.host = NewHost(b, procenv.Env{}, dir, HostHooks{DeliverJob: b.deliver})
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
	if verb == "mail.fallbacks" && b.ctx.Err() != nil {
		return nil, b.ctx.Err() // a window takes them from now on
	}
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

// deliver types text for codename by the rules of the window's messaging base
// (tui/agents/agentmessaging.go): nothing into an agent that may still be starting; then Enter, only
// into one whose prompts are reported and that shows none.
func (b *background) deliver(codename, text string, done func(error)) {
	b.Go(func(ctx context.Context) any {
		row, err := b.row(ctx, codename)
		if err != nil {
			return err
		}
		if corecrew.StartsWithItsEndpoint(feature.Str(row, "kind")) && !startedRow(row) {
			return agents.ErrAgentNotStarted
		}
		if err := b.q.Paste(codename, text); err != nil {
			return err
		}
		// NOTE: can't announce: a program says nothing when it has consumed a paste
		<-time.After(backgroundEnter)
		if row, err = b.row(ctx, codename); err != nil {
			return agents.ErrAgentTypedNotSent
		}
		if reported, _ := row["prompts_reported"].(bool); !reported || b.awaitsUser(ctx, codename) {
			return agents.ErrAgentTypedNotSent
		}
		if b.q.Enter(codename) != nil {
			return agents.ErrAgentTypedNotSent
		}
		return nil
	}, func(v any) {
		err, _ := v.(error)
		done(err)
	})
}

// row is codename's in crew.list.
func (b *background) row(ctx context.Context, codename string) (map[string]any, error) {
	v, err := b.q.Call(ctx, "crew.list")
	if err != nil {
		return nil, err
	}
	for _, e := range feature.AsList(v) {
		if m := feature.AsMap(e); feature.Str(m, "scope") == b.scope && feature.Str(m, "codename") == codename {
			return m, nil
		}
	}
	return nil, errors.New("the crew has no " + codename)
}

// awaitsUser is whether codename shows a prompt, as the inbox says it now. What can't be read is taken
// for one: an Enter would answer it.
func (b *background) awaitsUser(ctx context.Context, codename string) bool {
	v, err := b.q.Call(ctx, "inbox.watch", int64(0), int64(0))
	snap := feature.AsMap(feature.AsMap(v)["snapshot"])
	if err != nil || snap == nil || feature.Str(snap, "next") != "" {
		return true
	}
	for _, e := range feature.AsList(snap["attention"]) {
		if feature.Str(feature.AsMap(e), "codename") == codename {
			return true
		}
	}
	return false
}
