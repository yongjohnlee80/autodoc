package tui

import (
	"context"
	"errors"
	"fmt"

	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// restartTarget is the daemon a restart's question was asked about: Yes stops that run, or
// nothing. A question keeps its target from when it is shown, so a daemon that took the place of
// the one shown, while the question was open, is never the one stopped.
type restartTarget struct {
	instance string // its hello's instance. No restart is offered of a daemon that says none
	gen      uint64 // Session.Gen() when asked, for the connected daemon; 0 for a Stale() one
	version  string // what the question called running
	pid      int64  // its process: what is waited on once it is asked to stop
	// registrations: asked by the registrations dialog, whose offer a miss gives back (restartMissed)
	registrations bool
}

// connectedTarget is the connected daemon, as a question about it shows it.
func (h *Host) connectedTarget() restartTarget {
	return restartTarget{instance: h.session.Instance(), gen: h.session.Gen(), version: h.session.Version(), pid: h.session.PID()}
}

// staleTarget is old, the older daemon that refused this build's protocol.
func staleTarget(old *client.OlderServer) restartTarget {
	return restartTarget{instance: old.Instance, version: old.Version, pid: old.PID}
}

// canRestart is whether this program can bring a backend back once one is stopped: it starts
// daemons itself, or the installed autodoc it runs on serves it (productrestart.go).
func (h *Host) canRestart() bool {
	if h.product != nil {
		return h.installedNow.serves
	}
	return h.session.CanSpawn()
}

func (h *Host) showMismatch(mismatch *MismatchError) {
	old := h.session.Stale()
	h.mismatchTarget = restartTarget{}
	if old != nil {
		h.mismatchTarget = staleTarget(old) // what Restart Now stops is what this question shows
	}
	// a daemon that does not say which run it is cannot be named, and a restart stops a named run
	// or nothing: none is offered
	canRestart := mismatch.Server < mismatch.Client && h.canRestart() && (old == nil || old.Instance != "")
	var message string
	switch {
	case h.product != nil:
		message, canRestart = h.productMismatch(mismatch, old)
	case canRestart && h.restartAccepted && old != nil:
		// an older backend answered again after a restart this TUI asked for: something else starts
		// it (a supervisor's binary, say); offered again, the restart would loop
		canRestart = false
		message = h.trf("autodoc.text.restart.this_tui_speaks_protocol_autodoc_speaks_protocol_again",
			mismatch.Client, mismatch.Version, mismatch.Server, old.PID)
	case canRestart:
		message = h.trf("autodoc.text.restart.this_tui_speaks_protocol_autodoc_speaks_protocol_restart",
			mismatch.Client, mismatch.Version, mismatch.Server)
	default:
		message = h.trf("autodoc.text.restart.this_tui_speaks_protocol_autodoc_speaks_protocol_cannot",
			mismatch.Client, mismatch.Version, mismatch.Server)
	}
	h.set("App.mismatchQuestion", message)
	h.set("App.canRestartMismatch", canRestart)
	if !h.mismatchOpen {
		h.open("mismatch")
		h.mismatchOpen = true
	}
}

func (h *Host) closeMismatch() {
	if h.mismatchOpen {
		h.closeDialog("mismatch")
		h.mismatchOpen = false
	}
}

func (h *Host) restartMismatch() {
	if !h.canRestart() || h.restarting {
		return
	}
	if h.session.Stale() == nil && !h.connected {
		// the older backend is gone and the installed one did not start: start it again
		h.closeMismatch()
		h.start()
		return
	}
	if h.session.Stale() == nil || h.mismatchTarget.instance == "" {
		return // none to stop, or one the dialog offered no restart of: it names no run
	}
	h.closeMismatch()
	h.mismatchRecovery = true
	h.restartConfirmed(h.mismatchTarget)
}

// quitMismatch is the dialog's Quit, and Escape. Another program's is Not Now: the daemon is left
// running and the window stays as it is, not connected; System › Restart backend… asks again.
func (h *Host) quitMismatch() {
	h.mismatchOpen = false
	if h.product != nil {
		h.mismatchRecovery = false
		return
	}
	h.quit()
}

// RESTART — System › Restart backend…: the daemon stops, and the TUI's reconnect starts the autodoc
// installed now, so an update takes effect without quitting (AutoDB's SPC X). Indexing and
// embedding pick up where they stopped: their work is kept in the store.

// restartWait bounds waiting for the old daemon to exit before the new one is started.
const restartWait = client.RestartWait

// startRestart asks first, saying which version runs and which one a restart starts. The question
// keeps the daemon it is asked about (restartTarget).
func (h *Host) startRestart() {
	if h.product != nil {
		h.startProductRestart()
		return
	}
	if !h.canRestart() {
		h.notify(h.tr("autodoc.notice.restart.restart_this_tui_starts_no_daemon_so_nothing_wou"))
		return
	}
	var t restartTarget
	if old := h.session.Stale(); old != nil && !h.connected {
		t = staleTarget(old) // older than this TUI, refusing its protocol
	} else if h.session.PID() == 0 || !h.connected {
		h.notify(h.tr("autodoc.notice.restart.restart_not_connected_to_a_backend"))
		return
	} else {
		t = h.connectedTarget()
	}
	if t.instance == "" {
		h.notify(h.tr("autodoc.notice.restart.restart_this_backend_does_not_say_which_run_it_is"))
		return
	}
	running := t.version
	do(h, func(context.Context) feature.AnswerOf[string] {
		if h.installed == nil {
			return feature.Answered("", nil)
		}
		v, err := h.installed()
		if err != nil {
			return feature.Answered("?", nil)
		}
		return feature.Answered(v, nil)
	}, func(a feature.AnswerOf[string]) {
		installed := a.Value
		if a.Err() != nil {
			installed = "?" // reading it failed (it panicked): not known, as when it errs
		}
		h.ask(feature.Question{Title: h.tr("autodoc.question.restart.restart_the_backend"), Text: h.restartQuestion(running, installed), OnYes: func() { h.restartConfirmed(t) }})
	})
}

// restartQuestion asks to restart the backend that runs as running with the one installed, "" or
// "?" when its version is not known.
func (h *Host) restartQuestion(running, installed string) string {
	switch installed {
	case "", "?":
		return h.trf("autodoc.text.restart.restart_the_backend_autodoc_it_stops_and_starts", running)
	case running:
		return h.trf("autodoc.text.restart.restart_the_backend_autodoc_it_stops_and_starts_same", running, installed)
	}
	return h.trf("autodoc.text.restart.restart_the_backend_autodoc_it_stops_and_starts_as", running, installed)
}

// restartConfirmed stops t, the daemon its question was asked about; the connection's end brings
// the reconnect (watch), which waits for the old process to go and then starts the installed one.
// An older daemon, which refused this TUI's protocol, is stopped over a connection of its own
// protocol; there is no connection to end, so the wait and the start follow here. Either way the
// shutdown goes out only on a connection that is t's run's (Session.Shutdown, Session.StopStale):
// with another daemon there by now, nothing is stopped (restartMissed).
func (h *Host) restartConfirmed(t restartTarget) {
	if h.product != nil && h.restarting { // asked before the one under way was confirmed
		h.notify(h.tr("autodoc.notice.product.a_restart_is_under_way"))
		return
	}
	accepted := h.restartAccepted
	h.restartAccepted = true
	if h.product != nil {
		h.restartProduct(t, accepted)
		return
	}
	// until this TUI's daemon answers, another client only dials, so the build that serves next is
	// this one (handoff.go); a handoff that cannot be written fails open, as before
	if err := h.session.WriteHandoff(); err != nil {
		h.failed(h.tr("autodoc.notice.restart.restart_the_handoff_to_the_other_clients_was_not"), err)
	}
	if t.gen == 0 { // an older daemon, never connected to
		h.notify(h.trf("autodoc.notice.restart.asking_the_older_backend_autodoc_to_stop", t.version))
		do(h, func(ctx context.Context) error {
			if err := h.session.StopStale(ctx, t.instance); err != nil {
				return err
			}
			if !h.awaitExit(ctx, t.pid) {
				return fmt.Errorf("the older backend (pid %d) has not stopped after %s", t.pid, restartWait)
			}
			return nil
		}, func(err error) {
			if errors.Is(err, client.ErrInstanceChanged) {
				h.restartMissed(t, accepted)
				// from the start again: what answers now may admit this TUI, or be asked about in
				// its own turn
				h.start()
				return
			}
			if err != nil {
				h.session.RemoveHandoff()
				h.relaunchAfterRestart = false
				h.failed(h.tr("autodoc.notice.restart.restart"), err)
				if h.mismatchRecovery {
					h.set("App.mismatchQuestion", h.trf("autodoc.text.restart.restart_failed_retry_or_quit", err.Error()))
					h.open("mismatch")
					h.mismatchOpen = true
				}
				return
			}
			h.restartFrom = t.version
			h.session.ForgetStale() // it has stopped: a retry starts the installed one, not stops this again
			h.start()
		})
		return
	}
	h.restartPID, h.restartFrom = t.pid, t.version
	h.notify(h.tr("autodoc.notice.restart.asking_the_backend_to_stop"))
	do(h, func(ctx context.Context) error {
		return h.session.Shutdown(ctx, t.gen, t.instance)
	}, func(err error) {
		switch {
		case errors.Is(err, client.ErrInstanceChanged):
			h.restartPID, h.restartFrom = 0, ""
			h.restartMissed(t, accepted)
		case err != nil && t.gen == h.session.Gen():
			h.session.RemoveHandoff()
			h.restartPID, h.restartFrom = 0, ""
			h.relaunchAfterRestart = false
			h.failed(h.tr("autodoc.notice.restart.restart_refused"), err)
		}
	})
}

// restartMissed is a restart whose daemon was another by the time it was to be stopped: nothing
// was asked of the one there now. The handoff written for the restart goes, and so does the mark
// that a restart was made (accepted is what it was before), so a later mismatch is still offered
// one. The registrations dialog's restart was not made either, and its one offer a session was
// about a backend that is gone: both are given back, and the backend there now is compared in its
// own turn. An update's restart goes on to the UI alone: the backend it was to stop is gone already.
func (h *Host) restartMissed(t restartTarget, accepted bool) {
	h.session.RemoveHandoff()
	h.restartAccepted = accepted
	if t.registrations {
		h.registrationRestart, h.registrationOffered = false, false
		if h.connected { // between connections, the next one's own check compares
			h.checkRegistrations()
		}
	}
	if h.relaunchAfterRestart {
		h.relaunch()
		return
	}
	h.notify(h.tr("autodoc.notice.restart.restart_the_backend_is_another_by_now_nothing_was"))
}

// awaitExit is the Host's wait for a stopped daemon: until its process has gone, restartWait at most.
func awaitExit(ctx context.Context, pid int64) bool { return client.WaitGone(ctx, pid, restartWait) }
