package tui

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/yongjohnlee80/autodoc/core/kind"
	"github.com/yongjohnlee80/autodoc/core/registrations"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// REGISTRATIONS — a build's chunkers and formats
// (docs/decisions/search.md#registered-chunkers-and-derivers). Builds share one store and one
// socket, so the daemon this TUI finds may be another build's. Kinds are always the daemon's: it is
// the one indexing. A TUI whose binary registers more offers to restart the daemon as its own
// build, once a session and only forward: never when the daemon's registrations are not a strict
// subset of its own, so a community TUI never downgrades a Pro daemon, and two builds never flip it
// back and forth. Tables that are not comparable (a shared extension at another version) get a word
// on the status line; System › Restart backend… is how a newer build takes over then.

// checkRegistrations asks the daemon just connected for its registrations, and takes its kinds. The
// answer is the connection's, whichever workspace is entered meanwhile: a reconnect drops it.
func (h *Host) checkRegistrations() {
	tk := h.ticket(nil, feature.TicketSession)
	do(h, func(ctx context.Context) feature.AnswerOf[registrations.Tables] {
		caps, err := h.call(ctx, "sys.capabilities")
		if err != nil {
			return feature.AnswerFailed[registrations.Tables](err)
		}
		return feature.Answered(rpc.RegistrationsOf(caps))
	}, func(a feature.AnswerOf[registrations.Tables]) {
		if !tk.Current() {
			return
		}
		if a.Err() != nil {
			h.daemonTables, h.kinds = registrations.Tables{}, kind.Registrations{}
			h.failed(h.tr("autodoc.notice.registrations.the_backend_s_registrations"), a.Err())
		} else {
			h.daemonTables = a.Value
			h.kinds = kind.Registrations{Chunked: slices.Sorted(maps.Keys(a.Value.Chunkers)), Derived: slices.Sorted(maps.Keys(a.Value.Formats))}
			h.compareRegistrations()
		}
		h.tellBuffers(nil) // a file may be read as another kind by them
		if h.file.open {
			h.readPage() // a page opened before they came, or under another build's, reads by them now
			h.page.Kind = h.pageKind()
			h.reg.Reread(h.page)
		}
	})
}

// compareRegistrations decides what this TUI says of the daemon's registrations against its own.
func (h *Host) compareRegistrations() {
	if h.product != nil {
		return // the backend is the installed autodoc's, and so is what it reads: a restart would change neither
	}
	own, theirs := h.ownTables, h.daemonTables
	if own.Fingerprint() == theirs.Fingerprint() {
		return
	}
	lacks := strings.Join(theirs.Lacks(own), ", ")
	switch {
	case theirs.StrictSubsetOf(own) && h.registrationRestart:
		// a restart this TUI asked for, answered by a daemon that still lacks them: another build
		// serves this store (a supervisor's, or one started by hand); say which, and ask no more
		h.notifyOngoing(toastConnection, h.trf("autodoc.notice.registrations.the_backend_that_answered_after_the_restart_auto", h.session.Version(), h.session.PID(), lacks))
	case theirs.StrictSubsetOf(own) && !h.registrationOffered:
		h.registrationOffered = true
		h.registrationTarget = h.connectedTarget() // what Restart stops is the backend this question names
		h.registrationTarget.registrations = true
		h.set("App.registrationQuestion", h.trf("autodoc.text.registrations.this_backend_autodoc_lacks_which_this_build_read", h.session.Version(), lacks))
		// a backend that names no run cannot be the one a restart stops: none is offered
		h.set("App.canRestartRegistrations", h.canRestart() && h.registrationTarget.instance != "")
		h.open("registrations")
	case theirs.StrictSubsetOf(own), own.StrictSubsetOf(theirs):
		// offered once already, or the daemon reads more than this build: its own say
	case !h.registrationNoted:
		h.registrationNoted = true
		h.notify(h.trf("autodoc.notice.registrations.this_backend_reads_otherwise_than_this_build_it", lacks))
	}
}

// restartForRegistrations is the registration dialog's Restart: the daemon the dialog named stops
// over this connection, and the reconnect starts this build in its place.
func (h *Host) restartForRegistrations() {
	h.closeDialog("registrations")
	if h.registrationTarget.instance == "" {
		return // the dialog offered no restart
	}
	h.registrationRestart = true
	h.restartConfirmed(h.registrationTarget)
}

// holdLabel is how the hit list marks a hit of a document the daemon holds
// (docs/decisions/search.md#held-documents): one a chunker or a format it lacks made, searchable,
// never reinterpreted. It is in tr's language (h.tr, a Core's Tr).
func holdLabel(tr func(string) string, hold string) string {
	switch hold {
	case "":
		return ""
	case "stale":
		return tr("autodoc.text.registrations.held_changed_on_disk")
	case "unchecked":
		return tr("autodoc.text.registrations.held_not_yet_checked")
	}
	return tr("autodoc.text.registrations.held")
}
