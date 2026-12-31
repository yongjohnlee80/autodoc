package sessionhost

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/golib/server/rpc"
)

// Alone is the session as it is while no window is there: what serves its agents then
// (Options.Alone) calls the daemon through it, and types.
type Alone struct {
	h   *Host
	run *aloneRun
}

// ErrNoPaste is a program that takes no bracketed paste: text that nobody typed would reach it as keys.
var ErrNoPaste = errors.New("its program takes no paste")

// Scope is the session's crew scope, "" before it has one.
func (a Alone) Scope() string { return a.h.crew.is().Scope }

func (a Alone) StoreID() string { return a.h.crew.d.StoreID() }

// DaemonAddress is where the daemon is, "" when its connection doesn't say.
func (a Alone) DaemonAddress() string {
	if d, ok := a.h.crew.d.(interface{ Address() string }); ok {
		return d.Address()
	}
	return ""
}

// Call is a daemon call as the session's: the keeper's run and epoch take the place of the caller's.
func (a Alone) Call(ctx context.Context, verb string, params ...any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, crewCallWait)
	defer cancel()
	v, err, ok := CrewCallAs(verb, params, a.h.crew.is, func(verb string, tail []any) (any, error) {
		return a.h.askCrew(ctx, a.run, verb, tail...)
	})
	if ok {
		return v, err
	}
	if a.h.crew.is().State != CrewHeld {
		return nil, ErrCrewAway
	}
	return a.h.crew.d.Call(ctx, verb, params...)
}

// CrewCallAs is a crew verb of somebody's who holds the session's scope only through its host: a claim
// and a renewal are answered from how the crew is, a release does nothing, since the session goes on, and
// the rest of CrewVerbs is asked with what comes after the scope, the run and the epoch. ok is false for
// every other verb.
func CrewCallAs(verb string, params []any, is func() Crew, ask func(verb string, tail []any) (any, error)) (v any, err error, ok bool) {
	switch verb {
	case "crew.claim", "crew.renew":
		c, code := is(), crew.CodeStaleEpoch
		if verb == "crew.claim" {
			code = crew.CodeScopeBusy
		}
		switch c.State {
		case CrewHeld:
			return map[string]any{"epoch": c.Epoch}, nil, true
		case CrewLost:
			return nil, &rpc.Error{Code: code, Message: ErrCrewLost.Error()}, true
		}
		return nil, ErrCrewAway, true
	case "crew.release":
		return map[string]any{}, nil, true
	}
	lead := 3
	if NamesOther(verb) {
		lead = 4
	}
	if !isCrewVerb(verb) || len(params) < lead {
		return nil, nil, false
	}
	tail := params[lead:]
	if NamesOther(verb) {
		tail = params[:1]
	}
	v, err = ask(verb, tail)
	return v, err, true
}

// agent is codename's terminal: the one labelled so whose program runs as a crew agent.
func (a Alone) agent(codename string) (*held, error) {
	a.h.mu.Lock()
	defer a.h.mu.Unlock()
	for _, t := range a.h.terminals {
		if t.crewed && t.label == codename && t.over.Load() == nil {
			return t, nil
		}
	}
	return nil, errors.New("no agent " + codename + " runs in this session")
}

// Paste types text into codename's terminal as one bracketed paste, or nothing (ErrNoPaste).
func (a Alone) Paste(codename, text string) error {
	t, err := a.agent(codename)
	if err != nil {
		return err
	}
	t.mu.Lock()
	takes := t.scr.Modes().BracketedPaste
	t.mu.Unlock()
	if !takes {
		return ErrNoPaste
	}
	text = strings.Map(func(r rune) rune { // nothing in it ends the paste, or is a key
		if r < ' ' && r != '\n' && r != '\t' || r == 0x7f || r >= 0x80 && r < 0xa0 {
			return -1
		}
		return r
	}, text)
	t.in.add([]byte("\x1b[200~" + strings.ReplaceAll(text, "\n", "\r") + "\x1b[201~"))
	return nil
}

// Enter presses Enter in codename's terminal.
func (a Alone) Enter(codename string) error {
	t, err := a.agent(codename)
	if err == nil {
		t.in.add([]byte("\r"))
	}
	return err
}

// aloneAfter is how long the session has no window before its agents are served without one: a window
// that restarts is back sooner.
const aloneAfter = 3 * time.Second

// serveAlone runs Options.Alone whenever no window is there, until the host is done. A window that
// comes ends it, and it ends when what it had begun is done, beside the window: a job is one holder's
// until that one is gone, so the two take none twice.
func (h *Host) serveAlone(ctx context.Context) {
	var stop context.CancelFunc
	for ctx.Err() == nil {
		h.mu.Lock()
		alone, moved := h.at == nil, h.moved
		h.mu.Unlock()
		switch {
		case alone && stop == nil:
			select {
			// NOTE: timed, since a window that comes back at once needs none of this
			case <-time.After(h.opts.AloneAfter):
				var c context.Context
				c, stop = context.WithCancel(ctx)
				h.served.Add(1)
				go func() {
					defer h.served.Done()
					run := &aloneRun{}
					h.opts.Alone(c, Alone{h: h, run: run})
					h.mu.Lock()
					run.over = true
					h.mu.Unlock()
				}()
				continue
			case <-moved:
				continue
			case <-ctx.Done():
				return
			}
		case !alone && stop != nil:
			stop()
			stop = nil
		}
		select {
		case <-moved:
		case <-ctx.Done():
		}
	}
	if stop != nil {
		stop()
	}
}
