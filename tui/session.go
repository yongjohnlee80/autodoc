package tui

import (
	"context"
	"errors"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// CONNECTING — once when the program starts, and again whenever the connection ends.

// start connects, then lists the workspaces. It runs on the loop, once the program runs.
func (h *Host) start() {
	h.setConnected(false)
	h.showWhere("connecting")
	h.notifyOngoing(toastConnection, h.trf("autodoc.notice.session.connecting_to", h.session.Address()))
	connect := h.session.Connect
	if h.product != nil {
		h.dropGrants()
		connect = h.connectProduct
	}
	h.connecting = true
	do(h, connect, func(err error) {
		h.connecting = false
		var refused *refusedError
		if errors.As(err, &refused) {
			h.installedNow = refused.installed
		}
		if err != nil {
			h.showWhere("disconnected")
			// the status line has room for the reason; About has room for the paths
			var ce *ConnectError
			var me *MismatchError
			dialog := errors.As(err, &me) // one says why and what to do
			switch {
			case h.product != nil && h.product.Needs != "" && errors.Is(err, errNotInstalled):
				h.notifyOngoing(toastConnection, h.trf("autodoc.notice.product.not_connected", h.product.Title))
				h.showNoAutodoc()
				dialog = true
			case errors.As(err, &me) && me.Server < me.Client && h.product != nil:
				h.showWhere("older backend")
				h.notifyOngoing(toastConnection, h.trf("autodoc.notice.product.not_connected", h.product.Title)) // the dialog says why, and what to do
				h.showMismatch(me)
			case errors.As(err, &me) && me.Server < me.Client:
				h.showWhere("older backend")
				h.notifyOngoing(toastConnection, h.trf("autodoc.notice.session.the_backend_is_autodoc_protocol_older_than_this", me.Version, me.Server, me.Client))
				h.showMismatch(me)
			case errors.As(err, &me) && h.product != nil:
				h.showWhere("newer backend")
				h.notifyOngoing(toastConnection, h.trf("autodoc.text.product.needs_an_update", h.product.Title, me.Client, me.Version, me.Server))
				h.showMismatch(me)
			case errors.As(err, &me):
				h.showWhere("newer backend")
				h.notifyOngoing(toastConnection, h.trf("autodoc.notice.session.this_tui_protocol_is_older_than_the_backend_auto", me.Client, me.Version, me.Server))
				h.showMismatch(me)
			case errors.As(err, &ce):
				h.notifyOngoing(toastConnection, h.trf("autodoc.notice.session.connect_failed_no_daemon_answered_in_help_about", ce.Window))
			default:
				h.notifyOngoing(toastConnection, h.tr("autodoc.notice.session.connect_failed_help_about"))
			}
			h.connectErr = err
			h.aboutAfterConnect()
			if !h.started && !h.noDaemon && !dialog {
				h.noDaemon = true
				h.reg.Unconnected()
			}
			if h.mismatchRecovery && !errors.As(err, &me) {
				// the older backend stopped, and the installed one did not come up: the recovery stays
				// in its dialog, with the reason, and Restart Now tries the start again
				// (docs/decisions/search.md#protocol-mismatch-recovery)
				h.set("App.mismatchQuestion", h.trf("autodoc.text.session.the_installed_backend_did_not_start_restart_now", feature.WireMessage(err)))
				h.set("App.canRestartMismatch", h.canRestart())
				if !h.mismatchOpen {
					h.open("mismatch")
					h.mismatchOpen = true
				}
			}
			return
		}
		h.closeMismatch()
		h.mismatchRecovery = false
		if h.product != nil {
			if !h.restartSeen() {
				h.notifyDone(toastConnection, h.trf("autodoc.notice.session.connected_autodoc", h.session.Version()))
			}
		} else if h.restartFrom != "" {
			h.notifyDone(toastConnection, h.trf("autodoc.notice.session.backend_restarted_autodoc", h.restartFrom, h.session.Version()))
			h.restartFrom, h.restartPID = "", 0
		} else {
			h.notifyDone(toastConnection, h.trf("autodoc.notice.session.connected_autodoc", h.session.Version()))
		}
		h.session.RemoveHandoff() // a restart this TUI asked for has its daemon: the others may spawn again
		h.setConnected(true)
		if h.relaunchAfterRestart { // an update's restart: the new backend answers, the UI follows (update.go)
			h.relaunch()
		}
		h.checkRegistrations()
		h.entered = false // a new connection enters its workspace again, as the first did
		h.dropOtherStoresPrefs()
		h.loadPrefs()
		if h.product != nil {
			h.set("App.aboutSocket", h.session.Address()) // told at each connect, and not before
			h.aboutAfterConnect()
			h.adoptGrants()
		}
		if h.work != nil && h.crewless() {
			h.reportLeft()
			if h.sessionNamed != "" { // asked for before there was a daemon to answer
				h.learnSessionName(h.sessionName)
			}
			h.sessionList.connected()
		}
		h.loadStageRanker(false)
		h.loadWorkspaces()
		h.followEvents()
		h.watch()
		h.p.Post(h.offerRecovery) // once a start: unsaved work kept when AutoDoc last ended
		h.reg.Connected()
	})
}

// watch waits for the connection to end, then connects again. The epoch moves, so what was asked
// of the old connection is dropped when it answers.
func (h *Host) watch() {
	done, gen := h.session.Done(), h.session.Gen()
	do(h, func(ctx context.Context) feature.AnswerOf[bool] {
		select {
		case <-done:
			return feature.Answered(true, nil)
		case <-ctx.Done():
			return feature.Answered(false, nil)
		}
	}, func(a feature.AnswerOf[bool]) {
		// the watch failing (it panicked) is the connection's watch gone: connected again, as when
		// the connection ends, rather than never watched again
		ended := a.Value || a.Err() != nil
		if !ended || h.session.Gen() != gen {
			return
		}
		h.epoch++
		h.showWhere("disconnected")
		if pid := h.restartPID; pid != 0 {
			// a restart: the old daemon lets go of its workspaces after its socket, so the new one
			// starts once the old process is gone, or it would find them busy
			h.notifyOngoing(toastConnection, h.tr("autodoc.notice.session.restarting_the_backend_waiting_for_the_old_one_t"))
			do(h, func(ctx context.Context) feature.AnswerOf[bool] { return feature.Answered(h.awaitExit(ctx, pid), nil) }, func(a feature.AnswerOf[bool]) {
				if !a.Value { // not seen to stop, or the wait failed: reconnected anyway
					h.notify(h.trf("autodoc.notice.session.the_old_backend_pid_has_not_stopped_after_reconn", pid, restartWait))
				}
				h.start()
			})
			return
		}
		h.notifyOngoing(toastConnection, h.tr("autodoc.notice.session.disconnected_reconnecting"))
		h.start()
	})
}

// call calls the daemon from a worker, with the connection there is now.
func (h *Host) call(ctx context.Context, method string, params ...any) (any, error) {
	params, err := h.bounded(ctx, method, params)
	if err != nil {
		return nil, err
	}
	return h.session.Call(ctx, method, params...)
}

// callAt is call on the connection of generation gen, or client.ErrGenerationMoved with nothing
// sent (client.Session.CallAt).
func (h *Host) callAt(ctx context.Context, gen uint64, method string, params ...any) (any, error) {
	params, err := h.bounded(ctx, method, params)
	if err != nil {
		return nil, err
	}
	return h.session.CallAt(ctx, gen, method, params...)
}

// bounded is a call's params as they may be sent: work a gated script started carries its bounds
// (authority.go), and a call outside them is an error.
func (h *Host) bounded(ctx context.Context, method string, params []any) ([]any, error) {
	a, ok := authorityOf(ctx)
	if !ok {
		return params, nil
	}
	if err := a.check(method); err != nil {
		return nil, err
	}
	if !a.gated() {
		return params, nil
	}
	params, err := h.boundedParams(a, method, params)
	if err != nil {
		return nil, err
	}
	if before := h.seams.beforeSend; before != nil {
		before()
	}
	if err := a.stillIn(); err != nil { // checked as it is sent: the TUI may have left since
		return nil, err
	}
	return params, nil
}

// failed shows a failed call on the status line. One that found no workspace by a name may only have used a
// name that has moved, which the window has not heard of: the workspaces are listed first, and it is told
// when their names are as they were, so nothing else explains it. That a listing before it explained nothing
// says nothing of this one: the name may have moved since. Meanwhile, and for one that fails while they are
// being listed, nothing is said: what follows the page asks again by the name there is.
func (h *Host) failed(what string, err error) {
	tell := func() { h.notify(h.trf("autodoc.notice.session.text", what, feature.WireMessage(err))) }
	switch names := wsNames(h.workspaces.All()); {
	case feature.Code(err) != rpc.CodeNoSuchWorkspace:
		tell()
	case !h.wsUnsettled:
		h.wsWaits = append(h.wsWaits, func() {
			if wsNames(h.workspaces.All()) == names {
				tell()
			}
		})
		h.namesMayHaveMoved()
		h.loadWorkspaces()
	}
}
