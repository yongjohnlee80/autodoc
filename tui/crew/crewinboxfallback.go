package crew

import (
	"context"

	"github.com/yongjohnlee80/autodoc/core/mail"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// The fallback in the human's feed (docs/decisions/crew.md#the-fallback-exactly-once), in every window:
// mail that waits for an agent which reads it itself is told of; a message that nobody can deliver gives
// the user its text, but for the window whose crew host took it and told the user itself. A job of an
// earlier daemon's, whose host is away, shows as waiting for it until a later change says it was taken.

// fallbackToast is the toast id of job's wait for its host.
func fallbackToast(job string) string { return "crew-fallback:" + job }

// readFallback reads job (inbox.fallback), named by a feed change of kind, while gen is the
// connection's, and shows what it says: the latest read of the job only. The daemon answers each
// call on its own goroutine, so an earlier read (the job open, its host away) can land after a
// later one (delivered) and put the wait back up.
func (x *Inbox) readFallback(gen uint64, job, kind string) {
	if job == "" {
		return
	}
	x.asked++
	ask := x.asked
	x.reading[job] = ask
	x.c.Go(func(ctx context.Context) any {
		v, err := x.c.Call(ctx, "inbox.fallback", job)
		if err != nil {
			return err
		}
		return v
	}, func(v any) {
		if x.reading[job] != ask {
			return
		}
		delete(x.reading, job)
		if gen != x.gen {
			return
		}
		if _, failed := v.(error); failed { // an older daemon, a job gone, or a failure: the next change asks again
			return
		}
		x.showFallback(job, kind, feature.AsMap(v))
	})
}

// showFallback shows job's view m: waiting for its absent host while it is open or leased, else
// the wait ends; that its mail waits for the agent, as the feed first hears of it; an unknown outcome's
// text to the user, unless this window's host took the job.
func (x *Inbox) showFallback(job, kind string, m map[string]any) {
	id := fallbackToast(job)
	state, present := feature.Str(m, "state"), m["host_present"] == true
	if (state == mail.JobOpen || state == mail.JobLeased) && !present {
		text := x.c.Trf("autodoc.crew.fallback_waits", feature.Str(m, "from"), feature.Str(m, "recipient"), feature.Str(m, "scope"))
		x.fallbacks[job] = text
		if o, shown := x.open[id]; !shown || o.text != text {
			x.c.NotifyOngoingClick(id, text, nil)
			x.open[id] = crewOpen{text: text, done: x.c.Trf("autodoc.crew.fallback_went", feature.Str(m, "recipient"))}
		}
		return
	}
	if _, waited := x.fallbacks[job]; waited {
		delete(x.fallbacks, job)
		if _, shown := x.open[id]; shown {
			x.c.NotifyDone(id, x.fallbackEnded(m))
			delete(x.open, id)
		}
	}
	text := feature.Str(m, "text")
	waits := kind == mail.ChangeFallback && feature.Str(m, "outcome") == string(mail.FallbackUserTold)
	unknown := state == mail.JobUnknown && kind == mail.ChangeFallbackUnknown && (x.took == nil || !x.took(job))
	switch {
	case waits || unknown && text == "": // the mail is its agent's still, whatever came of a notice of it
		x.c.Notify(x.c.Trf("autodoc.notice.crewfallback.waits", feature.Str(m, "recipient"), feature.Str(m, "from")))
	case unknown:
		x.c.Notify(x.c.Trf("autodoc.notice.crewfallback.unknown", feature.Str(m, "recipient"), text))
	}
}

// fallbackEnded is what a job's ended wait says, by how it ended: delivered; typed into its agent's input
// by an earlier host, not sent; or not known to have arrived (its text is in a notice).
func (x *Inbox) fallbackEnded(m map[string]any) string {
	switch {
	case feature.Str(m, "state") == mail.JobUnknown:
		return x.c.Trf("autodoc.crew.fallback_unknown_ended", feature.Str(m, "recipient"))
	case feature.Str(m, "outcome") == string(mail.FallbackTypedNotSent):
		return x.c.Trf("autodoc.crew.fallback_typed", feature.Str(m, "recipient"))
	}
	return x.c.Trf("autodoc.crew.fallback_went", feature.Str(m, "recipient"))
}

// RecheckFallbacks reads again every job shown as waiting: a reconnected feed, or a scope that
// changed hands, may have left them stale.
func (x *Inbox) RecheckFallbacks() {
	for job := range x.fallbacks {
		x.readFallback(x.gen, job, mail.ChangeFallback)
	}
}
