package sessionhost

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/golib/server/rpc"
)

// KeepsSince is the daemon's first protocol that knows a kept scope (docs/decisions/crew.md#a-kept-scope).
// An older one refuses everything of such a scope, which says nothing about who owns it.
const KeepsSince = 59

const (
	renewEvery = 30 * time.Second // a third of the lease
	againAfter = 2 * time.Second  // after a daemon that doesn't answer
)

// Daemon is a connection to AutoDoc's daemon, made anew by Connect once it has ended.
type Daemon interface {
	Connect(ctx context.Context) error
	Done() <-chan struct{} // closed when the connection ends
	Protocol() int64       // what the daemon that answers serves
	StoreID() string
	Call(ctx context.Context, verb string, params ...any) (any, error)
	// CallStore is Call on a daemon of that store, or nothing.
	CallStore(ctx context.Context, store, verb string, params ...any) (any, error)
}

// CrewState is what a session's crew is to it now.
type CrewState string

const (
	CrewAway CrewState = "away" // no daemon that serves it answers: the scope is the session's still
	CrewHeld CrewState = "held"
	CrewLost CrewState = "lost" // the user let it go: nothing is claimed again without the user
	CrewNone CrewState = ""     // the session has no crew: its program runs no agents. It stays so
)

// ErrCrewAway is a crew call while no daemon serves the session's scope.
var ErrCrewAway = errors.New("the crew is not available now")

// ErrCrewLost is one after the scope was let go.
var ErrCrewLost = errors.New("this session's crew was let go")

// ErrNoCrew is one in a session that has no crew.
var ErrNoCrew = errors.New("this session has no crew")

// keeper is a session's connection to the daemon, which is told what happens in it (journal). It holds a session's crew scope for as long as the session lives, with a window or without: it
// claims it once, to keep, and from then on only renews it. A claim would take back what the user let
// go meanwhile; a renewal is refused then. The run token stays here. In a session without a crew nothing is claimed.
type keeper struct {
	d                Daemon
	scope, run, proc string
	changed          func(Crew) // told of each change, off every lock of the keeper's
	journal          *journal   // reported on the same connection; nil for none

	renew, again time.Duration // a test's are shorter

	mu    sync.Mutex
	state CrewState
	epoch int64             // 0 before the first claim is answered
	store string            // the store it was claimed in, or without a crew the first one met: another one is not asked
	owed  map[string]string // the ends not told yet, by agent session
	// with no scope of its own yet it claims the first of pick's that is free, else fresh, and tells picked
	pick   func() []string
	picked func(scope string)
	fresh  string
	trying string        // the one whose claim got no answer: asked first, for it may be the session's already
	undos  [][]any       // registrations that may have been made, and are wanted no more
	wake   chan struct{} // holds one: something is owed
}

// newScope is a scope that nobody has claimed, named as a window's is.
func newScope() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "autodoc:" + hex.EncodeToString(b)
}

func newKeeper(d Daemon, scope, run, proc string, changed func(Crew)) *keeper {
	return &keeper{d: d, scope: scope, fresh: newScope(), run: run, proc: proc, changed: changed, renew: renewEvery, again: againAfter,
		state: CrewAway, owed: map[string]string{}, wake: make(chan struct{}, 1)}
}

func (k *keeper) set(s CrewState) {
	k.mu.Lock()
	was := k.state
	if was == CrewLost || was == CrewNone {
		s = was // it is not found again by itself
	}
	k.state = s
	k.mu.Unlock()
	if s != was && k.changed != nil {
		k.changed(k.is())
	}
}

// is what the crew is to the session now.
func (k *keeper) is() Crew {
	if k == nil {
		return Crew{}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return Crew{State: k.state, Scope: k.scope, Epoch: k.epoch}
}

// keep runs until ctx ends.
func (k *keeper) keep(ctx context.Context) {
	for ctx.Err() == nil {
		if k.d.Connect(ctx) == nil {
			k.hold(ctx)
		}
		k.set(CrewAway) // but for one that is lost, which stays so: what happens is reported all the same
		select {
		// NOTE: timed, since nothing says when a daemon that is away is back
		case <-time.After(k.again):
		case <-ctx.Done():
		}
	}
}

// hold has the scope on one connection, for as long as it lasts and its daemon serves the scope.
func (k *keeper) hold(ctx context.Context) {
	// NOTE: timed, since a lease is
	tick := time.NewTicker(k.renew)
	defer tick.Stop()
	for {
		if !k.have(ctx) {
			return
		}
		k.set(CrewHeld)
		k.settle(ctx)
		k.report(ctx)
		select {
		case <-tick.C:
		case <-k.wake:
		case <-k.d.Done():
			return
		case <-ctx.Done():
			return
		}
	}
}

// have claims the scope the first time, and renews it every other. false is that this daemon doesn't
// serve it now, or that it is lost.
func (k *keeper) have(ctx context.Context) bool {
	k.mu.Lock()
	epoch, store, lost := k.epoch, k.store, k.state == CrewLost
	if k.state == CrewNone {
		defer k.mu.Unlock()
		if k.store == "" && k.d.Protocol() >= ReportsSince { // the first that keeps sessions
			k.store = k.d.StoreID()
		}
		return k.store != "" && k.store == k.d.StoreID()
	}
	k.mu.Unlock()
	if k.d.Protocol() < KeepsSince || store != "" && store != k.d.StoreID() {
		return false
	}
	if lost {
		return true // nothing is asked for it any more
	}
	if epoch == 0 {
		// One gap: let go between a claim whose answer was lost and this one, it is claimed again. No
		// agent can be registered by then.
		return k.claim(ctx)
	}
	_, err := k.d.Call(ctx, "crew.renew", k.scope, k.run, epoch)
	if codeOf(err) == crew.CodeStaleEpoch {
		k.set(CrewLost)
		return true
	}
	return err == nil
}

// claim is the first claim: of the scope that the host was given, or of one that an earlier window or session
// listed and nobody has now, the oldest first, as a window claims its own; so an agent has the folder, and
// the address, that it had before. With none free it is a new one.
func (k *keeper) claim(ctx context.Context) bool {
	names := []string{k.scope}
	if k.scope == "" {
		names = nil
		if k.trying != "" {
			names = append(names, k.trying)
		}
		if k.pick != nil {
			names = append(names, k.pick()...)
		}
		names = append(names, k.fresh)
	}
	for _, scope := range names {
		v, err := k.d.Call(ctx, "crew.claim", scope, k.run, k.proc, true)
		if codeOf(err) == crew.CodeScopeBusy {
			continue // another window's, or another session's
		}
		m, _ := v.(map[string]any)
		epoch, ok := m["epoch"].(int64)
		if err != nil || !ok {
			k.trying = scope // its answer may be lost: claimed again as it was, it is the same claim
			return false
		}
		k.mu.Lock()
		k.scope, k.epoch, k.store = scope, epoch, k.d.StoreID()
		k.mu.Unlock()
		if k.picked != nil {
			k.picked(scope)
		}
		return true
	}
	return false
}

// call is one of the crew's host verbs for the session's scope: params are what comes after the scope,
// the run token and the epoch.
func (k *keeper) call(ctx context.Context, verb string, params ...any) (any, error) {
	k.mu.Lock()
	state, epoch := k.state, k.epoch
	k.mu.Unlock()
	switch state {
	case CrewNone:
		return nil, ErrNoCrew
	case CrewLost:
		return nil, ErrCrewLost
	case CrewAway:
		return nil, ErrCrewAway
	}
	params = append([]any{k.scope, k.run, epoch}, params...)
	if NamesOther(verb) && len(params) == 4 { // these name the other scope first
		params = []any{params[3], k.scope, k.run, epoch}
	}
	v, err := k.d.Call(ctx, verb, params...)
	if codeOf(err) == crew.CodeStaleEpoch { // sooner than the next renewal finds it
		k.set(CrewLost)
	}
	return v, err
}

// report sends what happened in the session, to a daemon that keeps it; it reports whether all is sent.
func (k *keeper) report(ctx context.Context) bool {
	k.mu.Lock()
	store := k.store
	k.mu.Unlock()
	if k.journal == nil || k.d.Protocol() < ReportsSince || store != k.d.StoreID() || !k.journal.belongs(store) {
		return k.journal == nil
	}
	return k.journal.report(ctx, func(ctx context.Context, verb string, params ...any) (any, error) {
		return k.d.CallStore(ctx, store, verb, params...) // the keeper's loop may connect again meanwhile
	})
}

// sure is nil when the daemon says that the scope is the session's still.
func (k *keeper) sure(ctx context.Context) error {
	k.mu.Lock()
	epoch, state := k.epoch, k.state
	k.mu.Unlock()
	if state == CrewHeld {
		_, err := k.d.Call(ctx, "crew.renew", k.scope, k.run, epoch)
		if codeOf(err) != crew.CodeStaleEpoch {
			return err
		}
		k.set(CrewLost)
		state = CrewLost
	}
	switch state {
	case CrewLost:
		return ErrCrewLost
	case CrewNone:
		return ErrNoCrew
	}
	return ErrCrewAway
}

// ended says that agent session id is over: now, or once the daemon is back.
func (k *keeper) ended(id, why string) {
	k.mu.Lock()
	k.owed[id] = why
	k.mu.Unlock()
	k.poke()
}

// undo ends the session that a registration made, whose answer was lost: asked again as it was, it
// answers that session.
func (k *keeper) undo(register []any) {
	k.mu.Lock()
	k.undos = append(k.undos, register)
	k.mu.Unlock()
	k.poke()
}

func (k *keeper) poke() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// settle tells the daemon each end it hasn't been told, or not known to have been.
func (k *keeper) settle(ctx context.Context) {
	k.mu.Lock()
	undos := k.undos
	k.undos = nil
	k.mu.Unlock()
	for _, params := range undos {
		v, err := k.call(ctx, "crew.register", params...)
		m, _ := v.(map[string]any)
		id, _ := m["session"].(string)
		k.mu.Lock()
		switch {
		case id != "":
			k.owed[id] = crew.EndedStartFailed
		case codeOf(err) == 0: // no answer still; a refusal made nothing
			k.undos = append(k.undos, params)
		}
		k.mu.Unlock()
	}
	k.mu.Lock()
	owed := make(map[string]string, len(k.owed))
	for id, why := range k.owed {
		owed[id] = why
	}
	k.mu.Unlock()
	for id, why := range owed {
		_, err := k.call(ctx, "crew.exit", id, why)
		if c := codeOf(err); err == nil || c == crew.CodeBadCredential || c == crew.CodeStaleEpoch {
			k.mu.Lock()
			delete(k.owed, id)
			k.mu.Unlock()
		}
	}
}

// release gives the scope back: the session has ended.
func (k *keeper) release(ctx context.Context) error {
	_, err := k.call(ctx, "crew.release")
	return err
}

// codeOf is the daemon's code for err, 0 for none: a lost connection has none.
func codeOf(err error) int64 {
	var e *rpc.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}
