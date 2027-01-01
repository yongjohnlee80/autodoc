package tui

import (
	"context"
	"errors"
	"time"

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
	older   bool   // its range was read, and ends before that protocol
}

// installedAsk bounds what the installed autodoc is asked about itself, which it answers with no
// daemon. A refusal is shown once it has answered or this has passed: a binary that hangs must not
// hide what the daemon has already said.
const installedAsk = 5 * time.Second

// build asks the installed autodoc its version and its range, both at once, for wait at most. It runs
// off the loop. ctx ends the runs. What was not answered in time is not known: "?", and not served.
func (a installedAutodoc) build(ctx context.Context, wait time.Duration) installedBuild {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	version := make(chan string, 1)
	go func() {
		v, err := a.version(ctx)
		if err != nil {
			v = "?"
		}
		version <- v
	}()
	oldest, newest, err := a.protocols(ctx)
	return installedBuild{version: <-version, serves: err == nil && oldest <= rpc.Protocol && rpc.Protocol <= newest, older: err == nil && newest < rpc.Protocol}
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
		return &refusedError{MismatchError: me, installed: h.product.installed().build(ctx, h.seams.installedAsk)}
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
	case h.product.Needs != "" && installed.older && installed.version != "?": // a restart wouldn't help, whether the daemon can be named or not
		return h.trf("autodoc.text.product.needs_a_newer_autodoc", name, h.product.Needs, installed.version), false
	case old == nil || old.Instance == "":
		return h.trf("autodoc.text.product.the_backend_names_no_run", name, m.Client, m.Version, m.Server), false
	case !installed.serves && h.product.Needs != "":
		return h.trf("autodoc.text.product.needs_an_autodoc", name, h.product.Needs, m.Version), false
	case !installed.serves:
		return h.trf("autodoc.text.product.needs_another_autodoc", name, m.Client, m.Version, m.Server, installed.version), false
	case h.restartAccepted: // it answered after a restart this program asked for: offered again, it would loop
		return h.trf("autodoc.text.restart.this_tui_speaks_protocol_autodoc_speaks_protocol_again", m.Client, m.Version, m.Server, old.PID), false
	}
	says := h.trf("autodoc.text.product.restart_now_starts_the_installed_one", name, m.Client, m.Version, m.Server, installed.version)
	if h.product.Needs != "" && installed.version != "?" {
		says = h.trf("autodoc.text.product.an_older_autodoc_runs_still", name, h.product.Needs, m.Version, installed.version)
	}
	return says + " " + h.tr("autodoc.text.product.every_program_reconnects"), true
}

// showNoAutodoc is the same dialog when no AutoDoc is installed where this program looks for it.
func (h *Host) showNoAutodoc() {
	h.mismatchTarget = restartTarget{}
	h.set("App.mismatchQuestion", h.trf("autodoc.text.product.no_autodoc_is_installed", h.product.Title, h.product.Needs))
	h.set("App.canRestartMismatch", false)
	if !h.mismatchOpen {
		h.open("mismatch")
		h.mismatchOpen = true
	}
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
	case h.restarting:
		h.notify(h.tr("autodoc.notice.product.a_restart_is_under_way"))
		return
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
	inst, wait := h.product.installed(), h.seams.installedAsk
	do(h, func(ctx context.Context) feature.AnswerOf[installedBuild] {
		return feature.Answered(inst.build(ctx, wait), nil)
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

// errRestartLate is a restart the installed autodoc did not end in time. Whether the backend was
// stopped is not known: the window's connection, or its next one, shows.
var errRestartLate = errors.New("the installed autodoc did not finish in time")

// restartProduct is restartConfirmed for another program: the installed autodoc stops t and starts
// in its place, or stops nothing. A connected window's reconnect is its watch's, as its connection
// ends, and it may come before the installed autodoc has answered, to the same run or to another. So
// a restart is told of only once that answer names the daemon that serves and the window is on that
// one, whichever comes first (restartSeen). accepted is what restartAccepted was: a restart that was
// not made takes its mark back. A window left with no connection by then connects again here, so a
// refusal it shows is asked about afresh, with the mark as it is now. One restart is under way at a
// time (restarting): two would each give back the mark the other had set.
func (h *Host) restartProduct(t restartTarget, accepted bool) {
	h.restarting = true
	h.restartFrom, h.restartTo = "", ""
	h.notify(h.tr("autodoc.notice.restart.asking_the_backend_to_stop"))
	inst, wait := h.product.installed(), h.seams.productRestart
	do(h, func(ctx context.Context) feature.AnswerOf[client.Found] {
		ctx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		found, err := inst.restart(ctx, t.instance)
		if errors.Is(err, context.DeadlineExceeded) {
			err = errRestartLate
		}
		return feature.Answered(found, err)
	}, func(a feature.AnswerOf[client.Found]) {
		h.restarting = false
		err := a.Err()
		if err != nil {
			h.restartAccepted = accepted
		}
		switch {
		case err == nil:
			h.restartFrom, h.restartTo = t.version, a.Value.Instance
			if h.connected {
				h.restartSeen()
			}
		case errors.Is(err, client.ErrInstanceChanged):
			h.restartMissed(t, accepted)
		case errors.Is(err, errCannotServe):
			h.installedNow.serves = false
			h.failed(h.tr("autodoc.notice.restart.restart_refused"), err)
		default:
			h.failed(h.tr("autodoc.notice.restart.restart"), err)
		}
		if !h.connected && !h.connecting {
			h.start()
		}
	})
}

// restartSeen tells of a product's restart when the window is on the daemon it brought up. On
// another, the restart waits for the next connection, or is never told of: this daemon is not its.
func (h *Host) restartSeen() bool {
	if h.restartFrom == "" || h.restartTo == "" || h.session.Instance() != h.restartTo {
		return false
	}
	h.notifyDone(toastConnection, h.trf("autodoc.notice.session.backend_restarted_autodoc", h.restartFrom, h.session.Version()))
	h.restartFrom, h.restartTo = "", ""
	return true
}
