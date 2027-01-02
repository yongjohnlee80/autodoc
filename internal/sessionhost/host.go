package sessionhost

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/golib/tui/pty"
)

// Options are a Host's.
type Options struct {
	Session string // the session's id, told to whoever attaches
	Product string // the only product whose windows may attach
	// LetGo is how long a window that is taken over has to say that it let go; 0 is 2 s.
	LetGo time.Duration
	// Lonely is how long a host with nothing to keep, no window and no program that runs, waits for
	// one before it ends; 0 is 30 s.
	Lonely time.Duration

	// Daemon, when not nil, is the daemon that is told what happens in the session, and in which the session
	// keeps the crew scope Scope, as Proc.
	Daemon      Daemon
	Scope, Proc string
	// NoCrew is a session whose program runs no agents: it claims no scope, and only tells what happens.
	NoCrew bool
	// With no Scope, Scopes are those that may be free, the oldest first: the session has the first that is,
	// else a new one, and Claimed is told which.
	Scopes  func() []string
	Claimed func(scope string)
	// Journal is the file that what happens is kept in until the daemon has it; "" keeps none.
	Journal string
	// Alone, when not nil, serves the session's agents while no window is there: it is run then, and
	// its context ends when one comes. AloneAfter is how long after the last one; 0 is 3 s.
	Alone      func(context.Context, Alone)
	AloneAfter time.Duration

	start  func(pty.Cmd) (program, error) // a test's; nil starts a pseudo-terminal
	behind int                            // a test's; 0 is maxBehind
}

// acceptAgain is how long a host waits after a connection it could not take.
const acceptAgain = 100 * time.Millisecond

// Host keeps one session's terminals. Serve runs it.
type Host struct {
	opts Options
	crew *keeper // nil without a daemon
	log  *journal
	why  string // why it ends, with mu held

	// turn is held by the connection that is attaching, from the look at who has the session until it
	// has it: two windows that want it are taken one after the other.
	turn sync.Mutex

	mu        sync.Mutex
	terminals map[uint32]*held
	starting  map[uint32]startingAgent // those whose program is being started, by their terminal's id to be (editor.go)
	last      uint32
	at        *attachment // the window that has the session, nil for none
	ending    bool
	conns     map[net.Conn]bool
	idle      *time.Timer
	done      chan struct{} // closed once the host is to end

	// alive counts the programs, each from before its start until nothing of it is left, whoever has
	// or had its terminal: the host ends after the last. It is added to only with mu held and the
	// host not ending, so never once finish waits.
	alive sync.WaitGroup

	editorAt string // where the agents reach the page, "" for nowhere (editor.go); set before Serve

	jobs   map[string]job // the crew's jobs that were handed out and not reported done, by id (jobs.go)
	moved  chan struct{}  // closed, and made anew, each time at changes
	served sync.WaitGroup
	noted  sync.WaitGroup // the programs whose end isn't in the journal yet
}

// attachment is one window's hold of the session. What it orders is taken only while the host's at
// is this one, which is looked at with the host's lock, order by order.
type attachment struct {
	conn  net.Conn
	out   *sender
	letGo chan struct{} // closed once the window said that it let go
	once  sync.Once
	gone  chan struct{} // closed once its connection is over
	// crewed are the agent sessions registered for this window that have no program yet, and unsure
	// the registrations whose answer was lost, by their instance: both end with the window
	crewed map[string]bool
	unsure map[string][]any
	// answers is that the window takes the agents' calls of the page, edits those it has not answered
	answers  bool
	edits    map[uint32]waitingEdit
	lastEdit uint32
}

// New returns a host with no terminal.
func New(o Options) *Host {
	if o.LetGo == 0 {
		o.LetGo = 2 * time.Second
	}
	if o.Lonely == 0 {
		o.Lonely = 30 * time.Second
	}
	if o.AloneAfter == 0 {
		o.AloneAfter = aloneAfter
	}
	if o.behind == 0 {
		o.behind = maxBehind
	}
	if o.start == nil {
		o.start = func(c pty.Cmd) (program, error) { return pty.Start(c) }
	}
	h := &Host{opts: o, terminals: map[uint32]*held{}, starting: map[uint32]startingAgent{}, conns: map[net.Conn]bool{}, done: make(chan struct{}), moved: make(chan struct{})}
	if o.Daemon != nil {
		h.crew = newKeeper(o.Daemon, o.Scope, rand.Text(), o.Proc, h.crewIs)
		if o.NoCrew {
			h.crew.state = CrewNone
		}
		h.crew.pick, h.crew.picked = o.Scopes, o.Claimed
		h.log = newJournal(o.Journal, record{ID: o.Session, Product: o.Product, Scope: o.Scope, Proc: o.Proc, Created: time.Now().UnixNano()})
		h.log.wake, h.crew.journal = h.crew.poke, h.log
		h.log.add("made", "", "")
	}
	return h
}

// Serve answers the connections of ln, which lets in this user's processes alone (internal/ipc),
// until the session is ended, or there is nothing to keep and nobody comes. It closes ln, and
// returns once every program is over.
func (h *Host) Serve(ln net.Listener) error {
	h.look()
	defer h.keepCrew()()
	go func() {
		<-h.done
		_ = ln.Close()
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			select {
			case <-h.done:
				h.finish()
				return nil
			default:
			}
			if !errors.Is(err, net.ErrClosed) {
				// out of file handles, say: the programs run on, and a window can come later
				select {
				// NOTE: timed, since nothing says when a connection can be taken again
				case <-time.After(acceptAgain):
				case <-h.done:
				}
				continue
			}
			h.end("its socket closed")
			h.finish()
			return err
		}
		h.mu.Lock()
		if h.ending {
			h.mu.Unlock()
			_ = c.Close()
			continue
		}
		h.conns[c] = true
		h.mu.Unlock()
		go func() {
			h.serve(c)
			_ = c.Close()
			h.mu.Lock()
			delete(h.conns, c)
			h.mu.Unlock()
		}()
	}
}

// finish hangs up what still runs, all at once, and waits for it: for what a window closed just before
// too, and for a start that is still under way. A program that ignores the hang-up is killed only after
// a grace period, which this process must be there for. The price: a start that never returns, on a
// file system that hangs, keeps the ended host's process until it does.
func (h *Host) finish() {
	h.mu.Lock()
	var all []*held
	for _, t := range h.terminals {
		all = append(all, t)
	}
	for c := range h.conns {
		_ = c.Close()
	}
	h.mu.Unlock()
	for _, t := range all {
		go func() {
			defer h.alive.Done()
			t.hangUp()
		}()
	}
	h.alive.Wait()
}

// move says that at has changed, with the lock held.
func (h *Host) move() {
	close(h.moved)
	h.moved = make(chan struct{})
}

// end ends the session, for why.
func (h *Host) end(why string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.endLocked(why)
}

func (h *Host) endLocked(why string) {
	if !h.ending {
		h.why = why
		h.ending = true
		close(h.done)
	}
}

// look ends the host once it has kept nothing for as long as it waits: no window, and no program
// that runs. It is called when either may have changed.
func (h *Host) look() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.idle != nil {
		h.idle.Stop()
		h.idle = nil
	}
	if h.keeps() {
		return
	}
	h.idle = time.AfterFunc(h.opts.Lonely, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if !h.keeps() {
			h.endLocked("nothing ran in it")
		}
	})
}

// keeps, with the lock held.
func (h *Host) keeps() bool {
	if h.at != nil {
		return true
	}
	for _, t := range h.terminals {
		if !t.info().Ended {
			return true
		}
	}
	return false
}

// serve is one connection, from its hello to its end.
func (h *Host) serve(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second)) // who says nothing holds nothing
	f, err := readFrame(c)
	if err != nil {
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	if f.kind == kindEnd { // from whoever may end the session without a window's protocol
		h.end("by the user")
		return
	}
	var hi hello
	if f.kind != kindHello || f.read(&hi) != nil {
		return
	}
	a, no := h.attach(c, hi)
	if no != nil {
		_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, _ = c.Write(told(kindRefused, 0, no).append(nil))
		return
	}
	defer func() {
		close(a.gone)
		a.out.close()
		h.mu.Lock()
		had := h.at == a
		if had {
			h.at = nil
			h.move()
			h.log.add("detached", "", "")
		}
		h.mu.Unlock()
		if had {
			a.out.drop()
		}
		h.endCrewOf(a)
		h.look()
	}()
	for {
		f, err := readFrame(c)
		if err != nil {
			return
		}
		if f.kind == kindLetGo {
			a.once.Do(func() { close(a.letGo) })
			continue
		}
		if !h.order(a, f) {
			return
		}
	}
}

// attach gives the session to c's window, or says why not.
func (h *Host) attach(c net.Conn, hi hello) (*attachment, *refusal) {
	switch {
	case hi.Protocol < MinProtocol || hi.Protocol > Protocol:
		return nil, &refusal{Code: refusedProtocol, Min: MinProtocol, Max: Protocol}
	case hi.Product != h.opts.Product:
		return nil, &refusal{Code: refusedProduct}
	}
	h.turn.Lock()
	defer h.turn.Unlock()
	h.mu.Lock()
	old := h.at
	switch {
	case h.ending:
		h.mu.Unlock()
		return nil, &refusal{Code: refusedEnding}
	case old != nil && !hi.Takeover:
		h.mu.Unlock()
		return nil, &refusal{Code: refusedBusy}
	}
	h.at = nil // from here on the old window orders nothing
	h.mu.Unlock()
	answered := true
	if old != nil {
		old.out.drop()
		answered = h.release(old)
	}

	a := &attachment{conn: c, letGo: make(chan struct{}), gone: make(chan struct{}), crewed: map[string]bool{}, unsure: map[string][]any{},
		answers: hi.Edits, edits: map[uint32]waitingEdit{}}
	a.out = newSender(c)
	a.out.behind = h.opts.behind
	h.mu.Lock()
	if h.ending {
		h.mu.Unlock()
		a.out.close()
		return nil, &refusal{Code: refusedEnding}
	}
	h.at = a
	h.move()
	took := ""
	if old != nil {
		took = "from another window"
	}
	h.log.add("attached", "", took)
	a.out.send(told(kindWelcome, 0, welcome{Protocol: hi.Protocol, Session: h.opts.Session, Terminals: h.list(), Unanswered: !answered, Crew: h.crew.is(), Editor: h.editorAt}))
	h.mu.Unlock()
	h.look()
	return a, nil
}

// release tells a window that it is let go, and waits until it says that nothing of the session's
// goes on there any more. One that says nothing in time is cut off all the same; false says so.
func (h *Host) release(old *attachment) bool {
	old.out.send(frame{kind: kindTakeover})
	// NOTE: timed, since a window that hangs never answers, and the next one waits for this
	wait := time.NewTimer(h.opts.LetGo)
	defer wait.Stop()
	defer old.conn.Close()
	select {
	case <-old.letGo:
		return true
	case <-old.gone:
		// It went. It may have answered just before.
		select {
		case <-old.letGo:
			return true
		default:
			return false
		}
	case <-wait.C:
		return false
	}
}

// list, with the lock held.
func (h *Host) list() []Terminal {
	out := make([]Terminal, 0, len(h.terminals))
	for _, t := range h.terminals {
		out = append(out, t.info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// holding runs fn while a has the session, and reports whether it does: a takeover waits for fn, and
// nothing of a's is done after one.
func (h *Host) holding(a *attachment, fn func()) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.at != a || h.ending {
		return false
	}
	fn()
	return true
}

// order does what a's window says, and reports whether to go on listening. An order from a window
// that has the session no more is dropped; its connection stays for its last word.
func (h *Host) order(a *attachment, f frame) bool {
	switch f.kind {
	case kindOpen:
		var o opening
		if f.read(&o) != nil {
			return false
		}
		go h.open(a, o) // a slow start holds up nothing else that the window says
		return true
	case kindCrew:
		var ask crewAsk
		if f.read(&ask) != nil {
			return false
		}
		h.holding(a, func() { go h.crewCall(a, ask) })
		return true
	case kindFacts:
		var facts Facts
		if f.read(&facts) != nil {
			return false
		}
		h.holding(a, func() { h.log.tell(facts) })
		return true
	case kindEdited:
		var got editAnswer
		if f.read(&got) != nil {
			return false
		}
		h.holding(a, func() { a.edited(got) })
		return true
	case kindEnd:
		if h.holding(a, func() {}) {
			h.end("by the user")
		}
		return false
	}
	h.holding(a, func() {
		t := h.terminals[f.term]
		if t == nil {
			if f.kind == kindShow { // or its mirror would wait for it as long as the window has the session
				a.out.send(told(kindEnded, f.term, ended{Code: -1}))
			}
			return
		}
		switch f.kind {
		case kindShow:
			f := a.out.feed(t)
			t.jobs.ask(t, func(e *errands) { e.show = f })
		case kindInput:
			t.in.add(f.body)
		case kindResize:
			var s size
			if f.read(&s) == nil {
				t.jobs.ask(t, func(e *errands) { e.size = &s })
			}
		case kindClose:
			delete(h.terminals, f.term)
			go func() { // the hang-up has a grace period
				defer h.alive.Done()
				t.hangUp()
				h.look()
			}()
		}
	})
	return true
}

// open starts a program for a's window. Starting takes time, so it is done without the lock; one that
// has started when the window has the session no more is hung up again, and was never the session's.
func (h *Host) open(a *attachment, o opening) {
	var id uint32
	if !h.holding(a, func() {
		h.last++
		id = h.last
		h.alive.Add(1)
		h.starting[id] = startingAgent{by: a, label: o.Plan.Label, token: o.Plan.Editor}
	}) {
		return
	}
	t, err := startTerminal(id, o.Plan, h.opts.start)
	if err != nil {
		h.notStarted(id)
		h.alive.Done()
		a.out.send(told(kindOpened, 0, opened{No: o.No, Err: err.Error()}))
		return
	}
	kept := h.holding(a, func() {
		h.terminals[id] = t
		delete(h.starting, id) // under one lock, so that its token is known without a break
		delete(a.crewed, o.Plan.Crew)
		h.log.add(t.kind()+"_started", t.label, "")
		h.noted.Add(1)
		a.out.send(told(kindOpened, id, opened{No: o.No}))
	})
	if !kept {
		h.notStarted(id)
		defer h.alive.Done()
		t.hangUp()
		return
	}
	go func() {
		<-t.done
		h.agentEnded(t.editor)
		h.log.add(t.kind()+"_ended", t.label, fmt.Sprintf("exit %d", *t.over.Load()))
		h.noted.Done()
		if o.Plan.Crew != "" && h.crew != nil {
			h.crew.ended(o.Plan.Crew, crew.EndedExit)
		}
		h.look()
	}()
}
