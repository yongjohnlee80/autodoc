package sessionhost

import (
	"context"
	"fmt"
)

// THE CREW'S FALLBACK JOBS in a session's process (docs/decisions/sessions.md): mail that somebody is to
// type into an agent, leased by the daemon to the session's scope. Who asks for one may be gone before
// it takes it: a window that quits, or loses the session. So each job is the host's until it is
// reported done, and one whose holder went is offered to whoever asks next, as it was. That types
// nothing twice: who takes a job writes a record of it first (tui/crew's takeJob), and the next one,
// which reads the same records, finds what was begun.

// aloneRun is one run of what serves the session without a window. over is under the host's lock.
type aloneRun struct{ over bool }

// job is one that was handed out, and to whom: an *attachment or an *aloneRun.
type job struct {
	what any
	by   any
}

func jobID(v any) string { return jobText(v, "id") }

// jobText is a text of a job's, "" when it has none.
func jobText(v any, name string) string {
	m, _ := v.(map[string]any)
	s, _ := m[name].(string)
	return s
}

// jobTries is how many leases the job had before this one: the higher, the later.
func jobTries(v any) int64 {
	m, _ := v.(map[string]any)
	n, _ := m["tries"].(int64)
	return n
}

// has is whether by may still be handed something, with the lock held.
func (h *Host) has(by any) bool {
	switch by := by.(type) {
	case *attachment:
		return h.at == by
	case *aloneRun:
		return !by.over
	}
	return false
}

// askCrew is a crew verb for by, whose jobs are kept account of.
func (h *Host) askCrew(ctx context.Context, by any, verb string, params ...any) (any, error) {
	if verb == "mail.fallbacks" && h.anyLeft() {
		// They were leased to a scope that may have been let go since: the daemon says whether it is ours,
		// as it does for a job that it gives itself. The epoch is the same always: a scope is claimed once.
		if err := h.crew.sure(ctx); err != nil {
			return nil, err
		}
		if jobs := h.handLeft(by); len(jobs) > 0 {
			return map[string]any{"jobs": jobs}, nil
		}
	}
	v, err := h.crew.call(ctx, verb, params...)
	switch {
	case verb == "mail.fallbacks" && err == nil:
		m, _ := v.(map[string]any)
		jobs, _ := m["jobs"].([]any)
		h.hand(by, jobs)
	case verb == "mail.fallback_done" && len(params) > 1 && (err == nil || codeOf(err) != 0): // a report that got no answer may be lost
		h.reported(fmt.Sprint(params[0]), fmt.Sprint(params[1]))
	}
	return v, err
}

func (h *Host) anyLeft() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, j := range h.jobs {
		if !h.has(j.by) {
			return true
		}
	}
	return false
}

// handLeft gives by the jobs whose holder is gone, unless by is gone too.
func (h *Host) handLeft(by any) (out []any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.has(by) {
		return nil
	}
	for id, j := range h.jobs {
		if !h.has(j.by) {
			h.jobs[id] = job{what: j.what, by: by}
			out = append(out, j.what)
		}
	}
	return out
}

// hand notes that by was given jobs. One that by is no more there to take is left for the next.
func (h *Host) hand(by any, jobs []any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.jobs == nil {
		h.jobs = map[string]job{}
	}
	for _, j := range jobs {
		id := jobID(j)
		if was, ok := h.jobs[id]; id == "" || ok && jobTries(was.what) > jobTries(j) {
			continue // an older lease, whose answer comes late
		}
		h.jobs[id] = job{what: j, by: by}
	}
}

// reported forgets job id, reported under lease. A lease that lapsed is reported late, when the job was
// leased anew, maybe to another holder: that one is still to be reported.
func (h *Host) reported(id, lease string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if j, ok := h.jobs[id]; ok && jobText(j.what, "lease") == lease {
		delete(h.jobs, id)
	}
}

// dropJobs forgets them all: the scope that they were leased to is not the session's any more.
func (h *Host) dropJobs() {
	h.mu.Lock()
	h.jobs = nil
	h.mu.Unlock()
}
