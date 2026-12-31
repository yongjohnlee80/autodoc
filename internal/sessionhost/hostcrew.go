package sessionhost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// CrewVerbs are the crew's host verbs that a window may ask for: every one that carries the run token,
// but the four by which a scope is claimed, renewed, released and taken over, which are the host's alone.
// A session's window sends each of them here, or it would name a run that holds nothing (app's test
// reads the contracts for one that is missing). Each begins with the scope, the run and the epoch; crew.adopt
// and crew.discard name the other scope before them.
var CrewVerbs = []string{"crew.register", "crew.exit", "crew.wait", "crew.bridge_kill", "crew.adopt", "crew.discard",
	"mail.fallbacks", "mail.fallback_done", "inbox.send", "inbox.forward"}

func isCrewVerb(verb string) bool { return slices.Contains(CrewVerbs, verb) }

// NamesOther is whether verb names another scope before the session's.
func NamesOther(verb string) bool { return verb == "crew.adopt" || verb == "crew.discard" }

const (
	crewCallWait    = 40 * time.Second // for one verb's answer: longer than the longest wait for mail
	crewReleaseWait = 2 * time.Second  // for the release at the end: a daemon that doesn't answer holds up no end
	instanceParam   = 3                // where crew.register's instance is, after the scope, the run and the epoch
)

// keepCrew holds the session's scope from now on, until the function it answers gives it back.
func (h *Host) keepCrew() (stop func()) {
	if h.crew == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() { h.crew.keep(ctx); close(over) }()
	alone, notAlone := context.WithCancel(ctx)
	if h.opts.Alone != nil {
		h.served.Add(1)
		go func() { defer h.served.Done(); h.serveAlone(alone) }()
	}
	return func() {
		notAlone()
		served := make(chan struct{})
		go func() { h.served.Wait(); close(served) }()
		select {
		case <-served: // what was typed is reported, while the scope is still ours
		// NOTE: timed, since a question to the daemon may stay open for longer than anybody waits for an end
		case <-time.After(crewReleaseWait):
		}
		h.mu.Lock()
		why := h.why
		h.mu.Unlock()
		h.noted.Wait() // every program is over by now
		h.log.add("ended", "", why)
		last, done := context.WithTimeout(ctx, crewReleaseWait)
		if h.crew.report(last) {
			h.log.drop() // else the next window reports it
		}
		_ = h.crew.release(last) // ends its agents' sessions too
		done()
		cancel()
		<-over
	}
}

// crewIs tells the window that the crew's state changed.
func (h *Host) crewIs(Crew) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.at != nil {
		h.at.out.send(told(kindCrewIs, 0, h.crew.is())) // as it is now: two changes may come here in either order
	}
}

// crewCall does ask for a's window and answers it. What was registered for a window that is gone by
// then is ended again.
func (h *Host) crewCall(a *attachment, ask crewAsk) {
	out := crewAnswer{No: ask.No}
	var params []any
	if p, _ := whole(ask.Params).([]any); p != nil {
		params = p
	}
	var v any
	err := fmt.Errorf("a window may not ask for %s", ask.Verb)
	if h.crew == nil {
		err = ErrCrewAway
	} else if jobs := h.leftJobs(ask.Verb); jobs != nil {
		v, err = jobs, nil
	} else if slices.Contains(CrewVerbs, ask.Verb) {
		ctx, cancel := context.WithTimeout(context.Background(), crewCallWait)
		v, err = h.crew.call(ctx, ask.Verb, params...)
		cancel()
	}
	if err != nil {
		out.Err, out.Code = err.Error(), codeOf(err)
	} else {
		out.Result = v
	}
	session, unsure := "", false
	if ask.Verb == "crew.register" && len(params) > instanceParam {
		m, _ := v.(map[string]any)
		session, _ = m["session"].(string)
		unsure = err != nil && out.Code == 0 && !errors.Is(err, ErrCrewAway) && !errors.Is(err, ErrCrewLost)
	}
	kept := h.holding(a, func() {
		if session != "" {
			a.crewed[session] = true
		}
		if ask.Verb == "crew.exit" && err == nil && len(params) > 0 {
			id, _ := params[0].(string)
			delete(a.crewed, id)
		}
		if ask.Verb == "crew.register" && len(params) > instanceParam {
			instance := fmt.Sprint(params[instanceParam])
			delete(a.unsure, instance)
			if unsure {
				a.unsure[instance] = params
			}
		}
		a.out.send(told(kindCrewed, 0, out))
	})
	if kept {
		return
	}
	if err == nil {
		h.keepJobs(ask.Verb, v)
	}
	if session != "" {
		h.crew.ended(session, crew.EndedStartFailed)
	}
	if unsure {
		h.crew.undo(params)
	}
}

// keepJobs keeps the jobs of an answer that could not be handed over: the window that asked is gone.
// The daemon leased them to this scope, and offers one again only as one that somebody may have done.
func (h *Host) keepJobs(verb string, v any) {
	m, _ := v.(map[string]any)
	jobs, _ := m["jobs"].([]any)
	if verb != "mail.fallbacks" || len(jobs) == 0 {
		return
	}
	h.mu.Lock()
	h.jobs = append(h.jobs, jobs...)
	h.mu.Unlock()
}

// leftJobs gives them to whoever asks next, a window or what serves the session without one; nil is none.
func (h *Host) leftJobs(verb string) any {
	if verb != "mail.fallbacks" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	jobs := h.jobs
	h.jobs = nil
	if len(jobs) == 0 {
		return nil
	}
	return map[string]any{"jobs": jobs}
}

// endCrewOf ends what was registered for a's window and never got a program: nobody starts it now.
func (h *Host) endCrewOf(a *attachment) {
	if h.crew == nil {
		return
	}
	h.mu.Lock()
	crewed, unsure := a.crewed, a.unsure
	a.crewed, a.unsure = map[string]bool{}, map[string][]any{}
	h.mu.Unlock()
	for id := range crewed {
		h.crew.ended(id, crew.EndedStartFailed)
	}
	for _, params := range unsure {
		h.crew.undo(params)
	}
}
