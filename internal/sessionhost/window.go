package sessionhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

// Why a window is not attached, or not any more.
var (
	ErrBusy    = errors.New("another window has this session")
	ErrProduct = errors.New("this session is another program's")
	ErrEnding  = errors.New("this session is being ended")
	ErrTaken   = errors.New("another window took this session")
	ErrLeft    = errors.New("the window has left this session")
	ErrGone    = errors.New("the session's host is gone")
)

// ProtocolError is a host that doesn't speak this window's protocol: one too old, or a newer one.
type ProtocolError struct{ Min, Max int }

func (e *ProtocolError) Error() string {
	return fmt.Sprintf("this session's host speaks protocols %d to %d, and this program %d", e.Min, e.Max, Protocol)
}

// Window is a window's end of an attachment. It holds the session until it leaves, another takes it,
// or its connection ends; the programs go on all the same.
type Window struct {
	conn    net.Conn
	welcome welcome
	out     *sender
	letGo   func()

	mu          sync.Mutex
	mirrors     map[uint32]*Mirror
	opens       map[uint32]chan opened
	asks        map[uint32]chan crewAnswer
	ids         map[uint32]uint32 // of what was opened, by the order's number
	last        uint32
	crew        Crew
	crewChanged func(Crew)
	crewNews    chan struct{} // closed at each change of crew
	why         error         // why it is attached no more
	edit        EditFunc      // answers the agents' calls of the page; nil takes none (editor.go)
	editing     context.Context
	stopEdits   context.CancelFunc            // from the moment another window takes the session, and at the end
	edits       map[uint32]context.CancelFunc // the calls that go on
	done        chan struct{}
}

// Attach asks the host at the other end of c for the session. takeover is that the user agreed to
// take it from the window that has it. letGo is run once, on a goroutine of its own, when another
// window takes the session: it returns once nothing of the session's goes on in this one. On an error
// c is closed.
func Attach(c net.Conn, product string, takeover bool, letGo func(), more ...WindowOption) (*Window, error) {
	if letGo == nil {
		letGo = func() {}
	}
	w := &Window{conn: c, letGo: letGo, mirrors: map[uint32]*Mirror{}, opens: map[uint32]chan opened{}, asks: map[uint32]chan crewAnswer{}, crewNews: make(chan struct{}), ids: map[uint32]uint32{}, done: make(chan struct{}), edits: map[uint32]context.CancelFunc{}}
	w.editing, w.stopEdits = context.WithCancel(context.Background())
	for _, do := range more {
		do(w)
	}
	if err := w.greet(product, takeover); err != nil {
		w.stopEdits()
		_ = c.Close()
		return nil, err
	}
	w.out = newSender(c)
	go w.listen()
	return w, nil
}

func (w *Window) greet(product string, takeover bool) error {
	// A takeover waits for the other window; a host that says nothing at all is not waited for.
	_ = w.conn.SetDeadline(time.Now().Add(15 * time.Second))
	defer func() { _ = w.conn.SetDeadline(time.Time{}) }()
	if _, err := w.conn.Write(told(kindHello, 0, hello{Protocol: Protocol, Product: product, Takeover: takeover, Edits: w.edit != nil}).append(nil)); err != nil {
		return fmt.Errorf("%w: %w", ErrGone, err)
	}
	f, err := readFrame(w.conn)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrGone, err)
	}
	switch f.kind {
	case kindWelcome:
		if err := f.read(&w.welcome); err != nil {
			return err
		}
		w.crew = w.welcome.Crew
		return nil
	case kindRefused:
		var no refusal
		if err := f.read(&no); err != nil {
			return err
		}
		switch no.Code {
		case refusedBusy:
			return ErrBusy
		case refusedProduct:
			return ErrProduct
		case refusedEnding:
			return ErrEnding
		case refusedProtocol:
			return &ProtocolError{Min: no.Min, Max: no.Max}
		}
		return fmt.Errorf("the session's host refused: %s", no.Code)
	}
	return fmt.Errorf("the session's host answered with a frame of kind %d", f.kind)
}

// Session is the session's id.
func (w *Window) Session() string { return w.welcome.Session }

// Terminals are the terminals the session had when the window attached.
func (w *Window) Terminals() []Terminal { return append([]Terminal(nil), w.welcome.Terminals...) }

// Unanswered is that the window this one took the session from did not say that it let go: what it
// had begun may still be done there.
func (w *Window) Unanswered() bool { return w.welcome.Unanswered }

// Done is closed once the window is attached no more; Err then says why.
func (w *Window) Done() <-chan struct{} { return w.done }

func (w *Window) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.why
}

// Leave lets the session go on without a window. Mirrors that are closed afterwards, as a program's
// end closes its terminals, end no program.
func (w *Window) Leave() { w.over(ErrLeft) }

// End ends the session: every program in it is hung up.
func (w *Window) End() {
	w.out.send(frame{kind: kindEnd})
	select {
	case <-w.done: // the host hangs up on us
	// NOTE: timed, since a host that hangs never hangs up, and the user has ended the session
	case <-time.After(5 * time.Second):
		w.over(ErrGone)
	}
}

// over is the attachment's end, for the first reason that comes.
func (w *Window) over(why error) {
	w.mu.Lock()
	if w.why != nil {
		w.mu.Unlock()
		return
	}
	w.why = why
	all := make([]*Mirror, 0, len(w.mirrors))
	for _, m := range w.mirrors {
		all = append(all, m)
	}
	w.mu.Unlock()
	w.stopEdits()
	close(w.done)
	w.out.close()
	_ = w.conn.Close()
	for _, m := range all {
		m.over(why)
	}
}

func (w *Window) listen() {
	for {
		f, err := readFrame(w.conn)
		if err != nil {
			w.mu.Lock()
			taken := w.letGo == nil
			w.mu.Unlock()
			if taken {
				w.over(ErrTaken)
			} else {
				w.over(ErrGone)
			}
			return
		}
		switch f.kind {
		case kindEdit:
			var ask editAsk
			if f.read(&ask) == nil && w.edit != nil {
				w.answerEdit(ask)
			}
		case kindEditOver:
			var over editAnswer
			if f.read(&over) == nil {
				w.editOver(over.No)
			}
		case kindTakeover:
			w.stopEdits() // a card that is open here can say yes no more
			w.mu.Lock()
			letGo := w.letGo
			w.letGo = nil
			w.mu.Unlock()
			if letGo != nil {
				go func() {
					letGo()
					w.out.send(frame{kind: kindLetGo})
				}()
			}
		case kindCrewIs:
			var c Crew
			if f.read(&c) == nil {
				w.mu.Lock()
				w.crew = c
				close(w.crewNews)
				w.crewNews = make(chan struct{})
				changed := w.crewChanged
				w.mu.Unlock()
				if changed != nil {
					changed(c)
				}
			}
		case kindCrewed:
			var a crewAnswer
			if f.read(&a) != nil {
				continue
			}
			w.mu.Lock()
			answer := w.asks[a.No]
			delete(w.asks, a.No)
			w.mu.Unlock()
			if answer != nil {
				answer <- a
			}
		case kindOpened:
			var o opened
			if f.read(&o) != nil {
				continue
			}
			w.mu.Lock()
			answer := w.opens[o.No]
			delete(w.opens, o.No)
			w.ids[o.No] = f.term
			w.mu.Unlock()
			if answer != nil {
				answer <- o
			}
		case kindScreen, kindOutput, kindSized, kindEnded:
			w.mu.Lock()
			m := w.mirrors[f.term]
			w.mu.Unlock()
			if m != nil {
				m.take(f)
			}
		}
	}
}

// Crew is what the session's crew is to it now.
func (w *Window) Crew() Crew { w.mu.Lock(); defer w.mu.Unlock(); return w.crew }

// Tell says where the session is now, and what to call it when it has no name yet.
func (w *Window) Tell(f Facts) { w.out.send(told(kindFacts, 0, f)) }

// WaitCrew waits until the crew is held or lost: right after a host's start, it is neither yet.
func (w *Window) WaitCrew(ctx context.Context) (Crew, error) {
	for {
		w.mu.Lock()
		c, news := w.crew, w.crewNews
		w.mu.Unlock()
		if c.State == CrewHeld || c.State == CrewLost {
			return c, nil
		}
		select {
		case <-news:
		case <-w.done:
			return c, w.Err()
		case <-ctx.Done():
			return c, ErrCrewAway
		}
	}
}

// OnCrew has fn told of each change of Crew, off the caller's goroutine; fn must not wait.
func (w *Window) OnCrew(fn func(Crew)) { w.mu.Lock(); defer w.mu.Unlock(); w.crewChanged = fn }

// CrewCall asks the daemon, by way of the host, for one of the crew's host verbs in the session's
// scope: params are what comes after the scope, the run token and the epoch, which are the host's. The
// daemon's refusals come back as its own errors. An error without a code may have been done all the same.
func (w *Window) CrewCall(ctx context.Context, verb string, params ...any) (any, error) {
	answer := make(chan crewAnswer, 1)
	w.mu.Lock()
	if w.why != nil {
		defer w.mu.Unlock()
		return nil, w.why
	}
	w.last++
	no := w.last
	w.asks[no] = answer
	w.mu.Unlock()
	w.out.send(told(kindCrew, 0, crewAsk{No: no, Verb: verb, Params: params}))
	select {
	case a := <-answer:
		switch {
		case a.Code != 0:
			return nil, &rpc.Error{Code: a.Code, Message: a.Err}
		case a.Err != "":
			return nil, errors.New(a.Err)
		}
		return whole(a.Result), nil
	case <-w.done:
		return nil, w.Err()
	case <-ctx.Done():
		w.mu.Lock()
		delete(w.asks, no)
		w.mu.Unlock()
		return nil, ctx.Err()
	}
}

// Open starts a program in the session, and shows it.
func (w *Window) Open(p Plan) (*Mirror, error) {
	answer := make(chan opened, 1)
	w.mu.Lock()
	if w.why != nil {
		defer w.mu.Unlock()
		return nil, w.why
	}
	w.last++
	no := w.last
	w.opens[no] = answer
	w.mu.Unlock()
	w.out.send(told(kindOpen, 0, opening{No: no, Plan: p}))
	select {
	case o := <-answer:
		w.mu.Lock()
		id := w.ids[no]
		delete(w.ids, no)
		w.mu.Unlock()
		if o.Err != "" {
			return nil, errors.New(o.Err)
		}
		return w.Show(id), nil
	case <-w.done:
		return nil, w.Err()
	}
}

// Show shows one of the session's terminals. It is shown in one place: a Mirror of the same terminal
// that was shown before ends.
func (w *Window) Show(id uint32) *Mirror {
	m := &Mirror{w: w, id: id, waits: true, exited: make(chan struct{})}
	m.cond = sync.NewCond(&m.mu)
	w.mu.Lock()
	old, why := w.mirrors[id], w.why
	w.mirrors[id] = m
	w.mu.Unlock()
	if old != nil {
		old.over(ErrLeft)
	}
	if why != nil {
		m.over(why)
		return m
	}
	w.out.send(frame{kind: kindShow, term: id})
	return m
}

// Mirror is one of the session's terminals, for golib's Terminal to show.
type Mirror struct {
	w  *Window
	id uint32

	mu     sync.Mutex
	cond   *sync.Cond
	frames []terminal.TerminalFrame
	bytes  int
	waits  bool // for a whole screen: what comes before it is of no use
	ended  bool
	code   int
	why    error // why no more comes, though the program may go on
	exited chan struct{}
}

var _ terminal.TerminalMirror = (*Mirror)(nil)

// ID is the terminal's, in its session.
func (m *Mirror) ID() uint32 { return m.id }

// take keeps a frame until it is asked for. A Terminal that falls behind gives up what waits, and
// asks for the screen as it is now: the host's reading of other terminals waits for none.
func (m *Mirror) take(f frame) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ended || m.why != nil {
		return
	}
	add := func(t terminal.TerminalFrame) {
		m.frames = append(m.frames, t)
		m.bytes += len(t.Bytes)
	}
	switch f.kind {
	case kindScreen:
		rows, cols, draw, err := f.screen()
		if err != nil {
			return
		}
		m.frames, m.bytes, m.waits = nil, 0, false
		add(terminal.TerminalFrame{Kind: terminal.TerminalFrameScreen, Rows: rows, Cols: cols, Bytes: draw})
	case kindOutput:
		if m.waits {
			return
		}
		if m.bytes+len(f.body) > maxFrame { // a screen may be large by itself
			m.frames, m.bytes, m.waits = nil, 0, true
			m.w.out.send(frame{kind: kindShow, term: m.id})
			return
		}
		add(terminal.TerminalFrame{Kind: terminal.TerminalFrameOutput, Bytes: f.body})
	case kindSized:
		var s size
		if m.waits || f.read(&s) != nil {
			return
		}
		add(terminal.TerminalFrame{Kind: terminal.TerminalFrameSize, Rows: s.Rows, Cols: s.Cols})
	case kindEnded:
		var e ended
		if f.read(&e) != nil {
			e.Code = -1
		}
		m.ended, m.code = true, e.Code
		close(m.exited)
	}
	m.cond.Broadcast()
}

func (m *Mirror) over(why error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ended || m.why != nil {
		return
	}
	m.why = why
	close(m.exited)
	m.cond.Broadcast()
}

// Next waits for the next frame. After the last it answers io.EOF when the program is over, or the
// window has left; Wait tells the two apart.
func (m *Mirror) Next() (terminal.TerminalFrame, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for len(m.frames) == 0 && !m.ended && m.why == nil {
		m.cond.Wait()
	}
	if len(m.frames) == 0 {
		return terminal.TerminalFrame{}, io.EOF
	}
	f := m.frames[0]
	m.frames[0] = terminal.TerminalFrame{}
	m.frames = m.frames[1:]
	m.bytes -= len(f.Bytes)
	return f, nil
}

// Wait waits until the program is over, and answers its code. When the window is attached no more, or
// the terminal is shown elsewhere, it answers why: the program may go on.
func (m *Mirror) Wait() (int, error) {
	<-m.exited
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ended {
		return m.code, nil
	}
	return -1, m.why
}

// Write types to the program.
func (m *Mirror) Write(b []byte) (int, error) {
	if err := m.w.Err(); err != nil {
		return 0, err
	}
	m.w.out.send(frame{kind: kindInput, term: m.id, body: append([]byte(nil), b...)})
	return len(b), nil
}

// Resize asks for a size: the screen changes when the host says so.
func (m *Mirror) Resize(rows, cols int) error {
	if err := m.w.Err(); err != nil {
		return err
	}
	m.w.out.send(told(kindResize, m.id, size{Rows: rows, Cols: cols}))
	return nil
}

// Close hangs the program up, and the session forgets the terminal. After the window has left, or a
// Show elsewhere, it does nothing: the program goes on.
func (m *Mirror) Close() error {
	m.mu.Lock()
	why := m.why
	m.mu.Unlock()
	if why == nil {
		m.w.out.send(frame{kind: kindClose, term: m.id})
	}
	return nil
}

// Read is no way to read a Mirror.
func (m *Mirror) Read([]byte) (int, error) {
	return 0, errors.New("sessionhost: a mirror is read by its frames")
}
