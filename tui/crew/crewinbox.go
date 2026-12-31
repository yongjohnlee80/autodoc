package crew

import (
	"context"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	"github.com/yongjohnlee80/autodoc/core/mail"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE HUMAN'S CREW INBOX IN A WINDOW (docs/decisions/crew.md#the-human-inbox).
//
// Each window holds one inbox.watch long-poll, and every window shows the same thing: a toast for
// each open decision request and each raised attention (an agent waiting on a permission prompt),
// which ends in every window when the request is answered, dismissed or expires, or the attention
// clears; and one passing toast for each new report. The window keeps the open set, read from the
// daemon's snapshot, and reads the snapshot again whenever a change can alter it: the toasts follow
// the set, so a lost change or a reconnect never leaves a stale toast.

// crewInboxWait is how long one inbox.watch waits for a change: the daemon's most.
const crewInboxWait = 25 * time.Second

// crewInboxRetry is the wait after a failed watch, before the next, doubling with each failure in a
// row up to crewInboxRetryMax; an answer starts it over.
const (
	crewInboxRetry    = 5 * time.Second
	crewInboxRetryMax = 60 * time.Second
)

// watchRefused is whether err is the daemon refusing inbox.watch itself, which asking again never
// changes: its params (a TUI and daemon apart), or its gate. The watch then stops until the next
// connection, and the window says so once.
func watchRefused(err error) bool {
	switch feature.Code(err) {
	case golibrpc.CodeInvalidParams, golibrpc.CodeAccessDenied:
		return true
	}
	return false
}

// crewInboxCore is what the window's inbox needs of the program.
type crewInboxCore interface {
	Call(ctx context.Context, verb string, params ...any) (any, error)
	Go(fn func(context.Context) any, then func(any))
	After(d time.Duration, fn func())
	Notify(msg string)
	Tr(id string) string
	Trf(id string, args ...any) string
	NotifyOngoingClick(id, msg string, onClick func())
	NotifyDone(id, msg string)
	Set(key string, v any)
	Open(id string)
	Close(id string)
	Prefs() feature.PrefsView
	SetPref(name, value string)
	Bell()
	// Ask asks the user a question: a dismiss is asked first
	Ask(q feature.Question) feature.Asked
	// SetText sets the text of the layout's text area id (the reply's, at each opening)
	SetText(id, text string)
}

// crewOpen is one entry of the open set: what its toast says, and what its click does.
type crewOpen struct {
	text  string
	rings bool // a request or a permission prompt: newly open, it rings the bell (crewbell.go)
	click func()
	done  string // what the toast says once it leaves the set
}

// Inbox is the window's view of the human's inbox. Its fields are the loop's.
type Inbox struct {
	c     crewInboxCore
	raise func(session string) bool // raises this window's agent of session; false when it isn't here
	gen   uint64                    // bumped by each connection: an earlier connection's loop stops
	// genCtx is the connection's: cancelled by the next connection or the window's stop, so an
	// earlier connection's watch, in flight or not yet sent, holds no long-poll on the new one
	genCtx  context.Context
	stopGen context.CancelFunc
	cursor  int64
	// retry is the wait before the next watch after a failed one (crewInboxRetry, doubling), 0 after
	// an answer; refusedSaid that a refused watch was told of, once in the window's life
	retry       time.Duration
	refusedSaid bool
	open        map[string]crewOpen // the toasts shown, by toast id
	reports     map[string]bool     // the open reports a passing toast has announced, by message
	// waiting is the codenames of this window's scope with a raised attention: an agent showing a
	// permission or blocked prompt, which the messaging base never presses Enter into
	// (agentmessaging.go)
	waiting map[string]bool
	parts   snapshotParts // a snapshot's pages read so far
	// requests is the open requests, by message; replying the one the reply dialog is open on, ""
	// when it is closed; drafts the replies not sent, by request (crewreply.go)
	requests map[string]crewRequest
	replying string
	drafts   map[string]string
	// sending is each request's latest send, by attempt (attempt counts them): only its failure
	// keeps a draft
	sending map[string]uint64
	attempt uint64
	now     func() time.Time // the bell's clock
	rang    time.Time        // the last ring
	// fallbacks is the fallback jobs shown as waiting for their absent host, by job: each toast's
	// text (crewInboxFallback); took says which jobs this window's own crew host took, and told the
	// user of itself
	fallbacks map[string]string
	took      func(job string) bool
	// reading is each job's latest inbox.fallback read, by ask (asked counts them): two changes for
	// one job read twice, and only the later read's answer is shown, whichever lands last
	reading map[string]uint64
	asked   uint64
	// view is the inbox dialog, told how much is open and when that may have changed
	// (crewinboxview.go); nil: none
	view *InboxView
}

// NewInbox is the window's crew inbox and its dialog, each told of the other: raise brings an
// agent's tab forward, and took says which fallback jobs this window's own crew host took.
func NewInbox(c interface {
	crewInboxCore
	inboxCore
}, raise func(string) bool, took func(job string) bool) (*Inbox, *InboxView) {
	x := newCrewInbox(c, raise, took)
	x.view = newInboxView(c, x)
	return x, x.view
}

func newCrewInbox(c crewInboxCore, raise func(string) bool, took func(job string) bool) *Inbox {
	return &Inbox{c: c, raise: raise, took: took, open: map[string]crewOpen{}, reports: map[string]bool{},
		requests: map[string]crewRequest{}, drafts: map[string]string{}, sending: map[string]uint64{}, now: time.Now,
		fallbacks: map[string]string{}, reading: map[string]uint64{}}
}

func (*Inbox) Name() string            { return "crewInbox" }
func (x *Inbox) State() map[string]any { return x.replyState() }

// Connected starts the window's watch on each connection, from a snapshot: what changed while it
// was away is in it. The earlier connection's watch is cancelled, and its snapshot's pages read so
// far dropped.
func (x *Inbox) Connected() {
	x.endGen()
	x.gen++
	x.genCtx, x.stopGen = context.WithCancel(context.Background())
	x.cursor, x.parts, x.retry = 0, snapshotParts{}, 0
	x.watch(x.gen, "")
	x.RecheckFallbacks() // what changed while the feed was away
}

// Stopped cancels the watch: the window is closing.
func (x *Inbox) Stopped() { x.endGen() }

func (x *Inbox) endGen() {
	if x.stopGen != nil {
		x.stopGen()
	}
}

// watchAnswer is one inbox.watch's answer, or why there is none.
type watchAnswer struct {
	m   map[string]any
	err error
}

// watch asks the daemon for what changed after the cursor, or for a snapshot (cursor 0, or page,
// the snapshot's next part), and goes on from its answer while gen is the connection's.
func (x *Inbox) watch(gen uint64, page string) {
	cursor, genCtx := x.cursor, x.genCtx
	x.c.Go(func(ctx context.Context) any {
		if genCtx.Err() != nil {
			return watchAnswer{err: genCtx.Err()} // a newer connection's loop runs: nothing is sent
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(genCtx, cancel)()
		v, err := x.c.Call(ctx, "inbox.watch", cursor, crewInboxWait.Milliseconds(), page)
		m, _ := v.(map[string]any)
		return watchAnswer{m, err}
	}, func(v any) {
		if gen != x.gen {
			return // a newer connection's loop runs
		}
		r, _ := v.(watchAnswer)
		if r.err != nil || r.m == nil {
			if feature.Code(r.err) == golibrpc.CodeMethodNotFound {
				return // a daemon before crew: the next connection asks again
			}
			if watchRefused(r.err) {
				if !x.refusedSaid {
					x.refusedSaid = true
					x.c.Notify(x.c.Trf("autodoc.crew.inbox_refused", r.err.Error()))
				}
				return // asking again changes nothing: the next connection asks again
			}
			wait := max(x.retry, crewInboxRetry)
			x.retry = min(2*wait, crewInboxRetryMax)
			x.c.After(wait, func() {
				if gen == x.gen {
					if page != "" { // a snapshot's part, its page perhaps gone: the snapshot afresh
						x.cursor = 0
					}
					x.watch(gen, "")
				}
			})
			return
		}
		x.retry = 0
		x.answered(gen, cursor, page, r.m)
	})
}

// snapshotParts gathers a snapshot's pages until its last, each entry cut to what its toast (or a
// request's reply dialog) says: a request's body is kept, for the dialog; a report's never is.
type snapshotParts struct {
	items     []crewItem
	attention []crewAttention
}

// crewItem is an open request or report, as its toast says it.
type crewItem struct{ id, kind, from, subject, session, body string } // body: a request's, for its reply

// crewAttention is a raised attention, as its toast says it.
type crewAttention struct{ session, codename, kind, text string }

// add cuts snap's entries to their toasts' fields and keeps them: requests and reports only.
func (p *snapshotParts) add(snap map[string]any) {
	for _, it := range feature.AsList(snap["items"]) {
		m := feature.AsMap(it)
		if k := feature.Str(m, "kind"); k == "request" || k == "message" {
			it := crewItem{id: feature.Str(m, "message"), kind: k, from: feature.Str(m, "from"), subject: feature.Str(m, "subject"), session: feature.Str(m, "session")}
			if k == "request" {
				it.body = feature.Str(m, "body") // the reply dialog shows it; a report's is never kept
			}
			p.items = append(p.items, it)
		}
	}
	for _, a := range feature.AsList(snap["attention"]) {
		m := feature.AsMap(a)
		p.attention = append(p.attention, crewAttention{session: feature.Str(m, "session"), codename: feature.Str(m, "codename"),
			kind: feature.Str(m, "kind"), text: feature.Str(m, "text")})
	}
}

// answered applies one watch's answer to a watch at cursor asked, and asks the next. A snapshot's
// cursor is its first page's, the journal's high-water then; a next page echoes the cursor it was
// asked at, so the pages are asked at that one and it is kept through them. A watch at cursor 0
// answered with no snapshot found the journal empty: nothing is open.
func (x *Inbox) answered(gen uint64, asked int64, page string, m map[string]any) {
	if snap, ok := m["snapshot"].(map[string]any); ok {
		if page == "" {
			x.parts = snapshotParts{}
			x.cursor = feature.Num(m, "cursor")
			x.viewChanged() // what came since the dialog's last read is under this cursor: no change tells of it
		}
		x.parts.add(snap)
		if next := feature.Str(snap, "next"); next != "" {
			x.watch(gen, next) // the snapshot's next part, at its first page's cursor
			return
		}
		x.show(x.parts)
		x.parts = snapshotParts{}
		x.watch(gen, "")
		return
	}
	if asked == 0 && page == "" {
		x.show(snapshotParts{}) // an empty journal: what was shown, from before, is closed
	}
	x.cursor = feature.Num(m, "cursor")
	again, mailChanged := false, false
	for _, ch := range feature.AsList(m["changes"]) {
		c := feature.AsMap(ch)
		switch feature.Str(c, "kind") {
		case "request", "report", "answered", "dismissed", "read", "expired", "attention", "cleared":
			again = true // the open set may differ: read it again
		case mail.ChangeUndeliverable:
			mailChanged = true // a notice nobody could receive: the inbox dialog's Undeliverable
		case "focus":
			x.raise(feature.Str(c, "ref")) // the human asked for this agent: raised when it is this window's
		case mail.ChangeFallback, mail.ChangeFallbackDone, mail.ChangeFallbackUnknown:
			x.readFallback(gen, feature.Str(c, "ref"), feature.Str(c, "kind"))
		}
	}
	if again {
		x.cursor = 0
	}
	if again || mailChanged || asked == 0 && page == "" {
		x.viewChanged()
	}
	x.watch(gen, "")
}

// viewChanged has the inbox dialog, open, read its first page again.
func (x *Inbox) viewChanged() {
	if x.view != nil {
		x.view.changed()
	}
}

// show makes the toasts follow the open set p: a toast for each open request and raised attention
// not shown yet, the end of each shown one no longer open, and a passing toast for each new report.
// A request's click opens the reply dialog on it; an attention's shows its agent. The dialog open
// on a request that has left the set closes.
func (x *Inbox) show(p snapshotParts) {
	now, reports, requests := map[string]crewOpen{}, map[string]bool{}, map[string]crewRequest{}
	for _, it := range p.items {
		switch it.kind {
		case "request":
			requests[it.id] = crewRequest{id: it.id, from: it.from, subject: it.subject, body: it.body}
			id := it.id
			now["crew:"+it.id] = crewOpen{text: x.c.Trf("autodoc.crew.asks", it.from, it.subject), rings: true, click: func() { x.openReply(id) },
				done: x.c.Trf("autodoc.crew.request_closed", it.from, it.subject)}
		case "message":
			reports[it.id] = true
			if !x.reports[it.id] {
				x.c.Notify(x.c.Trf("autodoc.crew.reports", it.from, it.subject))
			}
		}
	}
	x.reports = reports // one read, so out of the set, is never back: forgotten
	if x.view != nil {
		x.view.openSet(len(reports), len(requests))
	}
	waiting := map[string]bool{}
	for _, a := range p.attention {
		session, codename := a.session, a.codename
		waiting[codename] = true
		now["crew-attention:"+session] = crewOpen{text: x.waitText(a), rings: a.kind == "permission",
			click: func() { x.raiseAttention(session, codename) }, done: x.c.Trf("autodoc.crew.no_longer_waits", codename)}
	}
	for job, text := range x.fallbacks { // a snapshot doesn't carry them: they stay until their job says
		now[fallbackToast(job)] = crewOpen{text: text, done: x.open[fallbackToast(job)].done}
	}
	x.requests = requests
	x.waiting = waiting
	for id := range x.drafts {
		if _, open := requests[id]; !open {
			delete(x.drafts, id) // answered, dismissed or expired: a draft for it can't be sent
		}
	}
	if _, open := requests[x.replying]; x.replying != "" && !open {
		x.replying = ""
		x.c.Close(ReplyDialog)
		x.c.Notify(x.c.Tr("autodoc.crew.answering_closed"))
	}
	for id, o := range x.open {
		if _, still := now[id]; !still {
			x.c.NotifyDone(id, o.done)
			delete(x.open, id)
		}
	}
	fresh := false
	for id, o := range now {
		prev, shown := x.open[id]
		fresh = fresh || (o.rings && !(shown && prev.rings)) // newly open, or newly asking (blocked, then a permission)
		if shown && prev.text == o.text {
			continue
		}
		x.c.NotifyOngoingClick(id, o.text, o.click)
		x.open[id] = o
	}
	if fresh {
		x.ring() // one ring for all that opened at once
	}
}

// waitText is an attention's toast: a permission prompt's and a blocked agent's in their own words,
// any other kind as the daemon names it.
func (x *Inbox) waitText(a crewAttention) string {
	switch a.kind {
	case "permission":
		return x.c.Trf("autodoc.crew.waits_permission", a.codename, a.text)
	case "blocked":
		return x.c.Trf("autodoc.crew.waits_blocked", a.codename, a.text)
	}
	return x.c.Trf("autodoc.crew.waits", a.codename, a.kind, a.text)
}

// awaitsUser reports whether codename's agent is showing a prompt it raised attention for (a
// permission or a blocked prompt), as the last snapshot says: an Enter typed into it would answer
// the prompt, not send a message.
func (x *Inbox) awaitsUser(codename string) bool { return x != nil && x.waiting[codename] }
