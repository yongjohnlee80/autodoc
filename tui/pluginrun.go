package tui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/internal/proctree"
	"github.com/yongjohnlee80/autodoc/plugin"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	tuicore "github.com/yongjohnlee80/golib/tui"
	"github.com/yongjohnlee80/golib/tui/style"
	widgetcore "github.com/yongjohnlee80/golib/tui/widget/core"
)

// A RUNNING PLUGIN — one started plugin's process: its dialog or service, the protocol both ways,
// and its closing (plugins.go).

// pluginRun is one plugin's process, its link and its dialog. Loop-owned unless marked.
type pluginRun struct {
	pl    *plugins
	e     pluginEntry
	cmd   *exec.Cmd
	tree  *proctree.Tree // cmd's, and what it starts
	link  *plugin.Link
	ctx   context.Context
	stop  context.CancelFunc
	out   *outQueue // to the sender goroutine
	log   *pluginLog
	float *widgetcore.Float // a modal dialog's; nil for a card, which is a panel, and a service
	box   *widgetcore.Box
	view  *pluginView // nil for a service, which has no surface

	ready, closing bool
	ending         bool // a stop has begun (letGo): closing follows
	// endReason is the run's end, sent in its plugin.close (protocol 7): set once, by the first stop
	// (stopFor, or stopPlugins as AutoDoc quits), never changed by a later one. Under mu: shutdown
	// reads it from any goroutine
	endReason string
	hidden    bool // Esc hid it (esc = "hide"), or a card's panel closed: the plugin runs, told plugin.hide
	opened    bool // plugin.open sent: at the dialog's first layout, or a service's start
	focused   bool // a card that holds the keys (plugin.focus true was sent)
	// active are the ids of the ongoing notices this run posted and has not ended (protocol 8):
	// acceptNotice's, on the loop; endNotices ends them when the run stops
	active      map[string]struct{}
	focusOnOpen bool // a card started by its command: it takes the keys at its first layout
	// early is what was sent before plugin.open: a command or the feed, for a plugin just started.
	// plugin.open goes first, then these, in order.
	early []outNote
	// the deadlines, as they were when it started
	handshake, grace, termGrace time.Duration

	// the reader's side, under mu: the latest frame, resolved, and whether host.ready came
	mu      sync.Mutex
	frame   [][]pluginCell
	readyIn atomic.Bool
	posted  atomic.Bool // a repaint is posted and not yet run
	// the host.calls waiting for their answers, by number, and how many were refused unanswered
	// (a number reused) or answered busy, under callMu (plugincall.go)
	callMu      sync.Mutex
	calls       map[int64]bool
	dupes, busy int

	// a pixel surface's (protocol 10, pluginsurface.go): its owner, the window's stream its view draws
	// (the gui build's *gui.Stream), and, under mu, the caret its plugin last reported
	surface       pixelSurface
	cells         bool // the plugin has the card show its cells, not its surface (host.surface.shown); the loop's
	noClipboard   bool // the card was told once that this terminal's clipboard can't be read
	surfaceStream any
	caret         plugin.Caret
	caretOK       bool
	pointer       tuicore.PointerShape // under mu: the plugin's last host.surface.cursor

	exited   chan struct{} // closed when the process has exited
	exitErr  error
	shutOnce sync.Once
	shutDone chan struct{}
}

// socket is where a plugin finds the daemon: a product's session is told its daemon, which can be
// another at each connect.
func (pl *plugins) socket() string {
	if pl.pluginOpt.Socket != "" {
		return pl.pluginOpt.Socket
	}
	return pl.c.DaemonAddress()
}

// startPlugin starts e's process, its link and its surface, and sends plugin.open: a dialog's at
// its first layout, a service's at once.
func (pl *plugins) startPlugin(e pluginEntry) (*pluginRun, error) {
	if what, ok := pl.folders.owner(e.dir); ok {
		// NOTE: every start comes here (the menu, a feed, a command, a script): a run started now
		// would run from a folder its removal or update is about to delete or move
		return nil, fmt.Errorf("its folder is being %s; open it again once that is done", what)
	}
	host, ok := pl.c.Overlay()
	if !ok && !e.m.Service() {
		return nil, errors.New("the screen is not ready")
	}
	var card *pluginView
	if e.m.Card() {
		pl.fixCards()
		if c := pl.cards[e.m.Name]; c != nil {
			card = c.view
		}
		if card == nil {
			return nil, errors.New("it is a card, and its panel is not built yet")
		}
	}
	surfaceChild, attachSurface, abortSurface := pl.openSurfaceChannel(e)
	if e.m.Surface != nil && e.m.Surface.Required && surfaceChild == nil {
		return nil, errors.New("it draws pixels, which need AutoDoc's GUI")
	}
	if abortSurface == nil {
		abortSurface = func() {}
	}
	toPlugin, hostOut, err := os.Pipe()
	if err != nil {
		abortSurface()
		return nil, err
	}
	hostIn, fromPlugin, err := os.Pipe()
	if err != nil {
		toPlugin.Close()
		hostOut.Close()
		abortSurface()
		return nil, err
	}
	log := openPluginLog(pl.pluginOpt.LogDir, e.m.Name)
	cmd := exec.Command(procenv.Resolve(pl.seams.env, e.m.Command[0]), e.m.Command[1:]...)
	cmd.Dir = e.dir
	cmd.Env = append(feature.OwnEnviron(pl.seams.env), fmt.Sprintf("AUTODOC_PLUGIN_PROTOCOL=%d", e.m.Protocol),
		"AUTODOC_PLUGIN_DIR="+e.dir, "AUTODOC_SOCKET="+pl.socket())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = toPlugin, fromPlugin, log
	if surfaceChild != nil {
		// fd 3: the side channel (docs/decisions/plugins.md#the-surface-side-channel)
		cmd.ExtraFiles = []*os.File{surfaceChild}
		cmd.Env = append(cmd.Env, plugin.SurfaceFDEnv+"=3")
	}
	// a tree of its own: its stop ends what it starts too
	tree, err := proctree.StartTree(cmd)
	toPlugin.Close() // the child's ends are the child's now
	fromPlugin.Close()
	if surfaceChild != nil {
		surfaceChild.Close()
	}
	if err != nil {
		hostIn.Close()
		hostOut.Close()
		log.Close()
		abortSurface()
		return nil, err
	}

	if why := tree.Contained(); why != nil {
		log.note(why.Error() + ": its stop ends the plugin alone")
	}
	r := &pluginRun{pl: pl, e: e, cmd: cmd, tree: tree, log: log, out: newOutQueue(),
		exited: make(chan struct{}), shutDone: make(chan struct{}),
		handshake: pl.seams.pluginHandshake, grace: pl.seams.pluginGrace, termGrace: pl.seams.pluginTermGrace}
	r.ctx, r.stop = context.WithCancel(pl.c.Context())
	if attachSurface != nil {
		attachSurface(r)
	}
	go func() {
		r.exitErr = cmd.Wait()
		log.Close()
		close(r.exited)
		pl.c.Post(r.exitedUnasked)
	}()
	r.link, err = plugin.NewLink(r.ctx, plugin.FileConn(hostIn, hostOut), r.onNote)
	if err != nil {
		r.stop()
		pl.shutDown(r)
		return nil, err
	}
	go r.sender()
	if e.m.Feed.Document {
		r.sendDocument(pl.document()) // after plugin.open: the note as it stands when it starts
	}
	if e.m.Service() {
		r.openAt(0, 0) // no surface to lay out: open it now
		return r, nil
	}

	if card != nil { // its panel is opened by what started it, once it is running (showCard)
		card.attach(r)
		return r, nil
	}
	r.view = &pluginView{run: r, pl: pl, w: e.m.Dialog.Width, h: e.m.Dialog.Height.Rows, fill: e.m.Dialog.Height.Pct > 0}
	r.box = widgetcore.NewBox(r.view, widgetcore.WithTitle(r.title(e.label())), widgetcore.WithBorder(style.BorderRounded),
		widgetcore.WithStyle(style.New().Background(style.TokenPanel).Foreground(style.TokenForeground)))
	opts := []widgetcore.FloatOption{widgetcore.WithModal(e.m.Modal()), widgetcore.WithAnchor(pluginAnchors[pl.placement(e)])}
	if pct := e.m.Dialog.Height.Pct; pct > 0 {
		opts = append(opts, widgetcore.WithSizeFraction(0, pct))
	}
	r.float = widgetcore.NewFloat(r.box, opts...)
	host.Attach(r.float)
	r.float.Show()
	return r, nil
}

// opened is the dialog's first layout: plugin.open, with the size it was laid out at, and the
// handshake's deadline from then.
func (r *pluginRun) openAt(w, h int) {
	r.opened = true
	o := plugin.Open{Protocol: r.e.m.Protocol, Width: w, Height: h, Theme: r.pl.pluginTheme()}
	if r.e.m.Protocol >= 7 {
		// a copy: the slot is the loop's, and the run's link must never hold it
		o.Session = maps.Clone(r.pl.sessions[r.e.m.Name])
	}
	r.send(plugin.MethodOpen, plugin.OpenParams(o))
	early := r.early
	r.early = nil
	for _, n := range early {
		r.send(n.method, n.params)
	}
	time.AfterFunc(r.handshake, func() {
		r.pl.c.Post(func() {
			if !r.ready && !r.closing {
				r.close(r.pl.c.Trf("autodoc.notice.pluginrun.did_not_answer_in", r.e.m.Name, r.handshake))
			}
		})
	})
}

// title is a modal dialog's title, saying what Esc does. A card's panel is headed by its title alone.
func (r *pluginRun) title(t string) string {
	if r.e.m.Dialog.Esc == "hide" {
		return r.pl.c.Trf("autodoc.text.pluginrun.esc_hides", t)
	}
	return r.pl.c.Trf("autodoc.text.pluginrun.esc_closes", t)
}

// hide is Esc under esc = "hide": the dialog goes, the plugin runs on, told so. A card's panel
// closes, and its plugin is told so as the panel goes (cardClosed).
func (r *pluginRun) hide() {
	if r.e.m.Card() {
		r.pl.hideCard(r)
		return
	}
	if r.hidden || r.closing {
		return
	}
	r.hidden = true
	r.float.Hide()
	r.send(plugin.MethodHide, plugin.EmptyParams())
}

// show brings the dialog back: its Plugins menu entry, chosen again. A card's panel opens, and its
// plugin is told so as it does (cardOpened).
func (r *pluginRun) show() {
	if r.e.m.Card() {
		r.pl.showCard(r, false)
		return
	}
	if r.float == nil {
		return
	}
	r.float.Show()
	if r.hidden {
		r.hidden = false
		r.send(plugin.MethodShow, plugin.EmptyParams())
	}
}

// placement is where e's dialog sits: the user's choice among its placements, or its first.
func (pl *plugins) placement(e pluginEntry) string {
	if p := asPrefs(pl.c.Prefs()).pluginPlace[e.m.Name]; slices.Contains(e.m.Dialog.Placements, p) {
		return p
	}
	return e.m.Dialog.Placements[0]
}

// send queues a notification for the plugin; before plugin.open it waits for it (early). A plugin
// that has not read pluginQueue of them is not answering: its dialog closes.
func (r *pluginRun) send(method string, params []any) {
	if r.closing {
		return
	}
	if !r.opened && method != plugin.MethodOpen {
		r.early = append(slices.DeleteFunc(r.early, func(n outNote) bool {
			return method == plugin.MethodDocument && n.method == plugin.MethodDocument
		}), outNote{method, params})
		return
	}
	if !r.out.push(outNote{method, params}) {
		r.close(r.pl.c.Trf("autodoc.notice.pluginrun.is_not_reading_what_it_is_sent", r.e.m.Name))
	}
}

// sendDocument sends d, as it can be sent: whole, or too large for the link (plugin.FitDocumentAt),
// in the form the plugin's protocol has (byte offsets from 4 on).
func (r *pluginRun) sendDocument(d plugin.Document) {
	p := r.e.m.Protocol
	r.send(plugin.MethodDocument, plugin.DocumentParamsAt(p, plugin.FitDocumentAt(p, d)))
}

// sender writes the queue to the plugin, off the loop; a write the plugin does not take within the
// link's timeout closes its dialog. It ends when the queue is closed, after sending what it holds.
func (r *pluginRun) sender() {
	for {
		n, ok := r.out.pop()
		if !ok {
			return
		}
		if err := r.link.Notify(r.ctx, n.method, n.params); err != nil {
			if r.ctx.Err() == nil {
				r.pl.c.Post(func() {
					r.close(r.pl.c.Trf("autodoc.notice.pluginrun.stopped_answering", r.e.m.Name, firstLine(err.Error())))
				})
			}
			r.out.drop()
			return
		}
	}
}

// onNote is the link's callback, on the link's goroutine: it must not block. A frame is resolved
// here and kept; the loop only paints the latest.
func (r *pluginRun) onNote(method string, params []any) {
	switch method {
	case plugin.MethodReady:
		p, err := plugin.ReadReady(params)
		if err == nil && p == r.e.m.Protocol {
			// here, not on the loop: the plugin's first frame follows at once, on this goroutine
			r.readyIn.Store(true)
		}
		r.pl.c.Post(func() { r.readied(p, err) })
	case plugin.MethodFrame:
		if !r.readyIn.Load() || r.e.m.Service() { // a service has nothing to draw into
			return
		}
		rows, dropped, err := plugin.ReadFrame(params)
		if err != nil {
			r.log.note("a frame refused: " + err.Error())
			return
		}
		frame, bad := resolveFrame(rows)
		if dropped+bad > 0 {
			r.log.note(fmt.Sprintf("a frame had %d malformed runs and %d unknown colours", dropped, bad))
		}
		r.mu.Lock()
		r.frame = frame
		r.mu.Unlock()
		if !r.posted.Swap(true) {
			r.pl.c.Post(func() {
				r.posted.Store(false)
				r.view.MarkDirty()
			})
		}
	case plugin.MethodTitle:
		if t, err := plugin.ReadTitle(params); err == nil && !r.e.m.Service() {
			r.pl.c.Post(func() { r.setTitle(t) })
		}
	case plugin.MethodSession:
		// decoded and bounded here, on the link's goroutine; the slot is written on the loop, by
		// acceptSession, for this run only if it is still the plugin's live run
		values, err := plugin.ReadSession(params)
		if err != nil || r.e.m.Protocol < 7 {
			r.log.note("host.session refused: " + sessionRefusal(err)) // never a value: a slot holds secrets
			return
		}
		r.pl.c.Post(func() { r.pl.acceptSession(r, values) })
	case plugin.MethodMenu:
		// decoded and bounded here, on the link's goroutine; applied on the loop by acceptMenu, for
		// this run only if it is still the plugin's live run
		u, err := plugin.ReadMenu(params)
		if err != nil || r.e.m.Protocol < 11 {
			r.log.note("host.menu refused: " + menuRefusal(err, r.e.m.Protocol))
			return
		}
		r.pl.c.Post(func() { r.pl.acceptMenu(r, u) })
	case plugin.MethodNotify:
		// decoded and bounded here, on the link's goroutine; posted on the loop by acceptNotice, for
		// this run only if it is still the plugin's live run
		n, err := plugin.ReadNotice(params)
		if err != nil || r.e.m.Protocol < 8 {
			r.log.note("host.notify refused: " + noticeRefusal(err, r.e.m.Protocol)) // the rule, never the message
			return
		}
		r.pl.c.Post(func() { r.pl.acceptNotice(r, n) })
	case plugin.MethodHostClose:
		// a card asks its panel to close, as Esc closes it: it hides, and runs on
		r.pl.c.Post(func() {
			if r.e.m.Card() {
				r.hide()
			} else {
				r.close("")
			}
		})
	case plugin.MethodCaret:
		c, ok, err := plugin.ReadCaret(params)
		if err != nil || r.surface == nil {
			return
		}
		r.mu.Lock()
		r.caret, r.caretOK = c, ok
		r.mu.Unlock()
	case plugin.MethodPointerShape:
		shape, err := plugin.ReadPointerShape(params)
		if err != nil || r.surface == nil {
			return
		}
		r.mu.Lock()
		r.pointer = pointerShapeOf(shape)
		r.mu.Unlock()
		r.pl.c.Post(func() { // a frame shows it, though the plugin presents none
			if v := r.view; v != nil {
				v.MarkDirty()
			}
		})
	case plugin.MethodSurfaceShown:
		shown, err := plugin.ReadSurfaceShown(params)
		if err != nil || r.surface == nil || r.e.m.Protocol < 13 {
			r.log.note("host.surface.shown refused: it wants a surface, at protocol 13, and shown, true or false")
			return
		}
		r.pl.c.Post(func() { r.surfaceShown(shown) })
	case plugin.MethodClipboardWrite:
		if text, err := plugin.ReadClipboardWrite(params); err == nil && r.surface != nil {
			r.pl.c.Post(func() {
				if v := r.view; v != nil && v.Context() != nil && v.mayWriteClipboard(r) {
					v.Context().CopyToClipboard(text)
				}
			})
		}
	case plugin.MethodCall:
		r.hostCall(params)
	case plugin.MethodTable, plugin.MethodRows, plugin.MethodTableEnd:
		r.onTable(method, params)
	}
}

// setTitle is host.title: a modal dialog's title, with what Esc does, or a card panel's heading.
func (r *pluginRun) setTitle(t string) {
	if r.closing {
		return
	}
	if r.e.m.Card() {
		r.pl.c.Set("App."+cardPanelID(r.e.m.Name)+"Title", t)
		return
	}
	r.box.SetTitle(r.title(t))
}

// readied is host.ready: the plugin's protocol, which must be the one its manifest says, and
// plugin.open told it.
func (r *pluginRun) readied(p int, err error) {
	switch {
	case r.closing || r.ready:
	case err != nil:
		r.close(r.pl.c.Trf("autodoc.notice.pluginrun.answered_wrongly", r.e.m.Name, err.Error()))
	case p != r.e.m.Protocol:
		r.close(r.pl.c.Trf("autodoc.notice.pluginrun.speaks_protocol_its_manifest_says", r.e.m.Name, p, r.e.m.Protocol))
	default:
		r.ready = true
	}
}

// exitedUnasked is the process gone: when nothing asked it to go, its dialog closes, saying why.
func (r *pluginRun) exitedUnasked() {
	if r.closing {
		return
	}
	why := r.pl.c.Trf("autodoc.notice.pluginrun.exited", r.e.m.Name)
	var ee *exec.ExitError
	if errors.As(r.exitErr, &ee) {
		why = r.pl.c.Trf("autodoc.notice.pluginrun.exited_with_its_status", r.e.m.Name, ee.ProcessState)
	}
	r.close(why)
}

// close closes the dialog at once and stops the plugin behind it: plugin.close, then SIGTERM after
// the seams' pluginGrace, then SIGKILL after pluginTermGrace, to its process group. why, when set, is a
// failure (CloseFailure), a sentence naming the plugin in the UI's language: a toast says it, with
// the last line the plugin wrote to its log; without one, it is a close as a dialog's (CloseClosed:
// a modal Esc, its own host.close).
func (r *pluginRun) close(why string) {
	reason := plugin.CloseClosed
	if why != "" {
		reason = plugin.CloseFailure
	}
	r.stopFor(reason, why)
}

// stopFor is the run's one stop transition, with its reason: the first stop sets closing (so every
// session write the run sends from now is dropped, acceptSession) and freezes the reason, then
// starts the shutdown; a later stop does nothing.
func (r *pluginRun) stopFor(reason, why string) {
	if r.closing || r.ending {
		return
	}
	r.letGo()
	r.closing = true
	r.mu.Lock()
	r.endReason = reason
	r.mu.Unlock()
	r.pl.endNotices(r) // before the run leaves pl.running: a replacement's notices are its own
	r.pl.forgetMenu(r)
	if r.focused {
		r.pl.c.Keep(r.pl.c.View("editor", "forceActiveFocus"))
	}
	if r.e.m.Card() && r.view != nil {
		r.pl.hideCard(r)
		r.view.detach(r)
		r.pl.c.Set("App."+cardPanelID(r.e.m.Name)+"Title", r.e.label())
	}
	if r.float != nil {
		if r.float.Shown() {
			r.float.Hide()
		}
		if host, ok := r.pl.c.Overlay(); ok {
			host.Detach(r.float)
		}
	}
	if r.pl.running[r.e.key()] == r {
		delete(r.pl.running, r.e.key())
		r.pl.refreshPlugins()
	}
	r.pl.tableOwnerGone(r)
	if r.surface != nil {
		r.surface.Close() // retires its buffers; each is destroyed at its last holder
	}
	r.pl.shutDown(r)
	if why != "" {
		msg := why // the plugin's name and what became of it, a sentence
		if last := r.log.last(); last != "" {
			msg = r.pl.c.Trf("autodoc.notice.pluginrun.reason_and_last_log_line", why, last)
		}
		r.pl.c.Notify(msg)
	}
}

// letGo begins a stop: what is down at the run's card is released, ahead of plugin.close and before closing has
// send drop it.
func (r *pluginRun) letGo() {
	r.ending = true // a queue that is full at one of these is not another stop
	if v := r.view; v != nil && v.run == r {
		v.releaseKeys()
	}
}

// shutdown stops the process, bounded; it is safe from any goroutine, and once.
func (r *pluginRun) shutdown() {
	r.shutOnce.Do(func() {
		defer close(r.shutDone)
		params := plugin.EmptyParams()
		if r.e.m.Protocol >= 7 {
			r.mu.Lock()
			reason := r.endReason
			r.mu.Unlock()
			params = plugin.CloseParams(reason)
		}
		r.out.push(outNote{plugin.MethodClose, params})
		r.out.close()
		select {
		case <-r.exited:
			// NOTE: a plugin is asked to close, then given grace to exit before SIGTERM, and termGrace
			// more before SIGKILL: a graceful stop, bounded so a stuck plugin cannot hold the TUI open.
		case <-time.After(r.grace):
			r.tree.Stop(false)
			select {
			case <-r.exited:
			// NOTE: SIGTERM's grace, before SIGKILL ends a plugin that ignores it.
			case <-time.After(r.termGrace):
				r.tree.Stop(true)
				<-r.exited
			}
		}
		r.tree.Close() // on Windows, what the plugin left running ends with its job
		r.stop()
		if r.link != nil {
			_ = r.link.Close()
		}
	})
}

// shutDown runs r's shutdown off the loop, r among pl.stopping until it is done.
func (pl *plugins) shutDown(r *pluginRun) {
	if pl.stopping == nil {
		pl.stopping = map[*pluginRun]struct{}{}
	}
	pl.stopping[r] = struct{}{}
	go func() {
		r.shutdown()
		pl.c.Post(func() { delete(pl.stopping, r) })
	}()
}

// stoppingIn is the runs of the plugin in dir that are stopping: the one a removal or an update
// just stopped, and any earlier run still in its close.
func (pl *plugins) stoppingIn(dir string) []*pluginRun {
	var runs []*pluginRun
	for r := range pl.stopping {
		if r.e.dir == dir {
			runs = append(runs, r)
		}
	}
	return runs
}

// pluginExitMargin is how long past a run's close deadlines its shutdown may take: the kill's
// reaping.
const pluginExitMargin = 2 * time.Second

// awaitShutdown waits, off the loop, until every run in runs is shut down, its process gone: bounded
// by the longest run's close deadlines and pluginExitMargin, so a process that outlives its kill
// cannot hold a removal or an update for ever. An error says which run is still there; its folder
// is to be left as it is.
func awaitShutdown(runs []*pluginRun) error {
	var bound time.Duration
	for _, r := range runs {
		bound = max(bound, r.grace+r.termGrace+pluginExitMargin)
	}
	// NOTE: each shutdown is itself bounded, but its last step waits on the kill's reaping, which
	// nothing bounds: the deadline keeps a process that outlives its kill from holding the folder.
	return awaitShutdownBy(runs, time.After(bound), bound)
}

// awaitShutdownBy is awaitShutdown's wait, until deadline fires. A run whose shutdown ended as the
// deadline came is one that ended: select picks either of two ready cases.
//
// The deadline fires once: a channel of time.After holds one value, which the first select to take
// it consumes. So its expiry is kept: once it has fired, every later run is only asked whether it
// is done, never waited for (a wait on the drained channel would never end).
func awaitShutdownBy(runs []*pluginRun, deadline <-chan time.Time, bound time.Duration) error {
	expired := false
	for _, r := range runs {
		if !expired {
			select {
			case <-r.shutDone:
				continue
			case <-deadline:
				expired = true
			}
		}
		select {
		case <-r.shutDone:
		default:
			return fmt.Errorf("%s did not exit within %s: its folder was left as it is", r.e.m.Name, bound)
		}
	}
	return nil
}

// own marks dir as owned by a removal or an update ("removed", "updated") until the hold's release:
// no run and no read starts in it meanwhile, and the hold's wait, on the operation's worker, waits
// for the reads already in it. It is exclusive: when another removal or update owns dir already,
// the hold is refused (!ok), says what that one is doing, and the caller does nothing (its release
// would end the other's fence). On the loop.
func (pl *plugins) own(dir, what string) *folderHold {
	if ok, other := pl.folders.own(dir, what); !ok {
		return &folderHold{other: other}
	}
	h := &folderHold{ok: true, fence: &pl.folders, dir: dir}
	bound := pl.folderReadWait
	h.waits = append(h.waits, func(ctx context.Context) error { return pl.folders.awaitReads(ctx, dir, bound) })
	return h
}

// stopPlugins stops every open plugin and waits for them, as the TUI quits: bounded by the close's
// deadlines, since they run at once. A run stopped before, still in its close, is waited for too.
func (pl *plugins) stopPlugins() {
	for _, r := range pl.running {
		// the quit's stop transition, as stopFor's: fenced and its reason frozen before the
		// shutdown, so no session write is accepted after, and the slots can go
		if !r.closing {
			r.letGo()
			r.closing = true
			r.mu.Lock()
			r.endReason = plugin.CloseQuit
			r.mu.Unlock()
			pl.endNotices(r)
		}
		go r.shutdown()
	}
	pl.sessions = nil
	for _, r := range pl.running {
		<-r.shutDone
	}
	for r := range pl.stopping {
		<-r.shutDone
	}
	pl.running, pl.stopping = map[string]*pluginRun{}, nil
}

// acceptSession is a session slot's one writer, on the loop: a write from a run that is stopping, or
// is no longer the plugin's live run (replaced by an update, removed), is dropped, so an old process
// cannot overwrite its replacement's slot or bring back a removed plugin's.
func (pl *plugins) acceptSession(r *pluginRun, values map[string]string) {
	if r.closing || pl.running[r.e.key()] != r {
		return
	}
	if pl.sessions == nil {
		pl.sessions = map[string]map[string]string{}
	}
	pl.sessions[r.e.m.Name] = values
}

// acceptNotice is a run's notices' one writer, on the loop, behind acceptSession's fence: a run
// stopping, or no longer the plugin's live run, posts nothing, so a notice queued before a stop
// cannot bring back a toast or touch its replacement's. Only active ids are kept: one ended is
// forgotten, and an ongoing one past MaxActiveNotices is refused.
func (pl *plugins) acceptNotice(r *pluginRun, n plugin.Notice) {
	if r.closing || pl.running[r.e.key()] != r {
		return
	}
	switch {
	case n.Ongoing:
		if _, ok := r.active[n.ID]; !ok && len(r.active) >= plugin.MaxActiveNotices {
			r.log.note(fmt.Sprintf("host.notify refused: more than %d ongoing notices", plugin.MaxActiveNotices))
			return
		}
		if r.active == nil {
			r.active = map[string]struct{}{}
		}
		r.active[n.ID] = struct{}{}
	case n.ID != "":
		delete(r.active, n.ID)
	}
	pl.c.NotifyAs(pluginNoticeNS(r.e.m.Name), n.ID, n.Message, n.Ongoing)
}

// endNotices ends each ongoing notice the run left, "<plugin>: stopped", once: it empties active.
// The stop transitions call it as they set closing (stopFor, stopPlugins), on the loop.
func (pl *plugins) endNotices(r *pluginRun) {
	for id := range r.active {
		pl.c.NotifyAs(pluginNoticeNS(r.e.m.Name), id, pl.c.Trf("autodoc.notice.pluginrun.stopped", r.e.label()), false)
	}
	r.active = nil
}

// pluginNoticeNS is a plugin's notices' namespace: a plugin's name has no ':' (pluginmanifest.go),
// so no plugin's ids reach another's or the host's.
func pluginNoticeNS(name string) string { return "plugin:" + name }

// noticeRefusal is why a host.notify was refused, without its message.
// acceptMenu is a host.menu from r, on the loop: the row's pushed title and whether it's enabled,
// kept until the plugin stops. A row its manifest doesn't declare is refused.
func (pl *plugins) acceptMenu(r *pluginRun, u plugin.MenuUpdate) {
	if r.closing || pl.running[r.e.key()] != r {
		return
	}
	row := pl.c.MenuRows().Find("plugin:"+r.e.m.Name, feature.FromManifest, u.ID)
	if row == nil {
		r.log.note("host.menu refused: no [[menu]] row " + strconv.Quote(u.ID))
		return
	}
	if u.Title != nil {
		t := *u.Title
		row.Pushed = &t
	}
	if u.Enabled != nil {
		row.Disabled = !*u.Enabled
	}
}

// forgetMenu forgets what r pushed to its plugin's rows: a stopped plugin's rows show their manifest's
// titles, enabled.
func (pl *plugins) forgetMenu(r *pluginRun) {
	for _, row := range pl.c.MenuRows().Rows {
		if row.Owner == "plugin:"+r.e.m.Name && row.Source == feature.FromManifest {
			row.Pushed, row.Disabled = nil, false
		}
	}
}

// menuRefusal is why a host.menu was refused.
func menuRefusal(err error, protocol int) string {
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("the manifest's protocol %d is before 11", protocol)
}

func noticeRefusal(err error, protocol int) string {
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("the manifest's protocol %d is before 8", protocol)
}

// sessionRefusal is why a host.session was refused, without any of its values.
func sessionRefusal(err error) string {
	switch {
	case err == nil:
		return "the plugin's manifest says a protocol before 7"
	case errors.Is(err, plugin.ErrSessionBounds):
		return "over the slot's bounds"
	}
	return "malformed"
}
