package crew

import (
	"context"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	corecrew "github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/mail"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// The window's part in the crew's fallback (docs/decisions/crew.md#the-fallback-exactly-once): by asking
// (mail.fallbacks) it takes part, and the daemon then tells the user of mail that its agents didn't
// receive in time (crewinboxfallback.go). It types nothing into an agent. A daemon of an earlier version
// hands it jobs to type: those go to the user instead.

const (
	// fallbackWait is how long one mail.fallbacks waits (corecrew.MaxWait).
	fallbackWait = corecrew.MaxWait
	// NOTE: can't announce: a failed poll (a lost connection, a store failure) says nothing about
	// when the daemon answers again, so the window asks again after a fixed gap.
	fallbackRetry = 5 * time.Second
)

// fallbackJob is one job as an earlier daemon's mail.fallbacks gives it.
type fallbackJob struct{ ID, Lease, Codename, Kind, From, Text string }

// pollFallbacks takes part while claim gen is the current one, and asks again as soon as one answer is
// handled.
func (h *CrewHost) pollFallbacks(gen uint64) {
	if gen != h.gen || h.scope == "" || !h.tells {
		return
	}
	scope, epoch := h.scope, h.epoch
	h.c.Go(func(ctx context.Context) any {
		v, err := h.c.Call(ctx, "mail.fallbacks", scope, h.run, epoch, fallbackWait.Milliseconds())
		if err != nil {
			return err
		}
		return v
	}, func(v any) {
		if gen != h.gen {
			return
		}
		if err, _ := v.(error); err != nil {
			switch feature.Code(err) {
			case golibrpc.CodeMethodNotFound: // a daemon before protocol 42: no fallback, ever, from it
				return
			case corecrew.CodeStaleEpoch: // the scope changed hands: the renewal claims again, and that claim polls
				return
			}
			h.c.After(fallbackRetry, func() { h.pollFallbacks(gen) })
			return
		}
		for _, e := range feature.AsList(feature.AsMap(v)["jobs"]) {
			m := feature.AsMap(e)
			h.takeJob(fallbackJob{ID: feature.Str(m, "id"), Lease: feature.Str(m, "lease"), Codename: feature.Str(m, "codename"),
				Kind: feature.Str(m, "kind"), From: feature.Str(m, "from"), Text: feature.Str(m, "text")})
		}
		h.c.After(0, func() { h.pollFallbacks(gen) }) // off this answer's stack: the next poll waits on the daemon
	})
}

// takeJob gives j, an earlier daemon's, to the user, once, and reports that nobody can tell whether its
// agent has it. One offered again, its report lost, is reported again.
func (h *CrewHost) takeJob(j fallbackJob) {
	if s, ok := h.c.(sessionScoped); ok && s.SessionLost() {
		return // the session offers it to whoever has it now
	}
	if h.taken == nil {
		h.taken = map[string]bool{}
	}
	if !h.taken[j.ID] {
		h.taken[j.ID] = true
		if corecrew.ReadsItsMail(j.Kind) { // its mail waits for it: j is a notice, with nothing of the mail
			h.c.Notify(h.c.Trf("autodoc.notice.crewfallback.waits", j.Codename, j.From))
		} else {
			h.c.Notify(h.c.Trf("autodoc.notice.crewfallback.unknown", j.Codename, j.Text))
		}
	}
	scope, epoch, ok := h.held()
	if !ok {
		return
	}
	h.c.Go(func(ctx context.Context) any {
		_, err := h.c.Call(ctx, "mail.fallback_done", scope, h.run, epoch, j.ID, j.Lease, string(mail.FallbackUnknown))
		return err
	}, func(any) {}) // not taken, the job is offered again
}

// TookJob is whether this run took job, and so told the user of it itself.
func (h *CrewHost) TookJob(job string) bool { return h.taken[job] }
