package tui

import (
	"context"
	"errors"

	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// ANOTHER PROGRAM AND ITS BACKEND. Such a program (Options.Product) runs on the daemon of the
// installed autodoc, and is held to its own protocol: a daemon that refuses it is said in the
// mismatch dialog, with what would put it right. A restart is the installed autodoc's to make, and
// only when that build serves this program; otherwise the daemon is left running.

// installedBuild is what the installed autodoc said of itself, when it was last asked: with each
// refusal, and at each restart asked for.
type installedBuild struct {
	version string // "?" when it could not be read
	serves  bool   // it serves this program's protocol. Not when its range could not be read
}

// build asks the installed autodoc its version and its range. It runs off the loop.
func (a installedAutodoc) build(ctx context.Context) installedBuild {
	b := installedBuild{version: "?"}
	if v, err := a.version(); err == nil {
		b.version = v
	}
	oldest, newest, err := a.protocols(ctx)
	b.serves = err == nil && oldest <= rpc.Protocol && rpc.Protocol <= newest
	return b
}

// refusedError is a daemon's refusal of this program's protocol, with the installed build as it was
// right after.
type refusedError struct {
	*MismatchError
	installed installedBuild
}

func (e *refusedError) Unwrap() error { return e.MismatchError }

// connectProduct is the session's Connect for another program.
func (h *Host) connectProduct(ctx context.Context) error {
	err := h.session.Connect(ctx)
	var me *MismatchError
	if errors.As(err, &me) {
		return &refusedError{MismatchError: me, installed: h.product.installed().build(ctx)}
	}
	return err
}

// productMismatch is what the mismatch dialog says to another program's user, and whether it offers
// a restart of old, the daemon that refused; nil when that one could not be named.
func (h *Host) productMismatch(m *MismatchError, old *client.OlderServer) (string, bool) {
	name, installed := h.product.Title, h.installedNow
	switch {
	case m.Server > m.Client:
		return h.trf("autodoc.text.product.needs_an_update", name, m.Client, m.Version, m.Server), false
	case old == nil || old.Instance == "":
		return h.trf("autodoc.text.product.the_backend_names_no_run", name, m.Client, m.Version, m.Server), false
	case !installed.serves:
		return h.trf("autodoc.text.product.needs_another_autodoc", name, m.Client, m.Version, m.Server, installed.version), false
	case h.restartAccepted: // it answered after a restart this program asked for: offered again, it would loop
		return h.trf("autodoc.text.restart.this_tui_speaks_protocol_autodoc_speaks_protocol_again", m.Client, m.Version, m.Server, old.PID), false
	}
	return h.trf("autodoc.text.product.restart_now_starts_the_installed_one", name, m.Client, m.Version, m.Server, installed.version) +
		" " + h.tr("autodoc.text.product.every_program_reconnects"), true
}

// retryMismatch is the dialog's Retry, for another program: the daemon is looked for again, and
// nothing is stopped.
func (h *Host) retryMismatch() {
	if h.product == nil || h.connected || h.connecting {
		return
	}
	h.closeMismatch()
	h.start()
}

// startProductRestart is System › Restart backend… for another program. With no daemon to name (the
// last connect failed, or its daemon could not be named) it looks for one again.
func (h *Host) startProductRestart() {
	var t restartTarget
	switch old := h.session.Stale(); {
	case h.connecting:
		h.notify(h.tr("autodoc.notice.restart.restart_not_connected_to_a_backend"))
		return
	case h.connected:
		t = h.connectedTarget()
	case old != nil:
		t = staleTarget(old)
	default:
		h.retryMismatch()
		return
	}
	if t.instance == "" {
		h.notify(h.tr("autodoc.notice.restart.restart_this_backend_does_not_say_which_run_it_is"))
		return
	}
	inst := h.product.installed()
	do(h, func(ctx context.Context) feature.AnswerOf[installedBuild] {
		return feature.Answered(inst.build(ctx), nil)
	}, func(a feature.AnswerOf[installedBuild]) {
		if a.Err() != nil {
			h.failed(h.tr("autodoc.notice.restart.restart"), a.Err())
			return
		}
		h.installedNow = a.Value
		if !a.Value.serves {
			h.notify(h.trf("autodoc.notice.product.the_installed_autodoc_does_not_serve", h.product.Title, rpc.Protocol, a.Value.version))
			return
		}
		h.ask(feature.Question{Title: h.tr("autodoc.question.restart.restart_the_backend"),
			Text:  h.restartQuestion(t.version, a.Value.version) + " " + h.tr("autodoc.text.product.every_program_reconnects"),
			OnYes: func() { h.restartConfirmed(t) }})
	})
}

// restartProduct is restartConfirmed for another program: the installed autodoc stops t and starts
// in its place, or stops nothing. A connected window's reconnect is its watch's, as its connection
// ends; one that never connected starts again here. accepted is what restartAccepted was: a restart
// that was not made takes its mark back, so the next refusal is offered one.
func (h *Host) restartProduct(t restartTarget, accepted bool) {
	h.restartFrom = t.version
	h.notify(h.tr("autodoc.notice.restart.asking_the_backend_to_stop"))
	inst := h.product.installed()
	do(h, func(ctx context.Context) error {
		_, err := inst.restart(ctx, t.instance)
		return err
	}, func(err error) {
		if err != nil {
			h.restartFrom, h.restartAccepted = "", accepted
		}
		switch {
		case err == nil:
		case errors.Is(err, client.ErrInstanceChanged):
			h.restartMissed(t, accepted)
		case errors.Is(err, errCannotServe):
			h.installedNow.serves = false
			h.failed(h.tr("autodoc.notice.restart.restart_refused"), err)
		default:
			h.failed(h.tr("autodoc.notice.restart.restart"), err)
		}
		if t.gen == 0 && !h.connected && !h.connecting {
			h.start()
		}
	})
}
