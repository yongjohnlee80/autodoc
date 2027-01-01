package sessionhost

import (
	"errors"
	"sync"
	"sync/atomic"

	"github.com/yongjohnlee80/autodoc/internal/agentserver"
	"github.com/yongjohnlee80/golib/tui/pty"
	"github.com/yongjohnlee80/golib/tui/vt"
)

const (
	// maxBehind is how much of a terminal's output waits for a window that reads slowly. Past it the
	// window gets the screen anew: the program is never held up.
	maxBehind = 4 << 20
	// maxInput is how much input waits for a program that doesn't read it.
	maxInput = 1 << 20

	maxSize = 4096 // rows and columns: a screen's cells are made at once
)

// program is what a terminal runs: *pty.PTY, and a test's.
type program interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Resize(rows, cols int) error
	Wait() (int, error)
	Close() error
}

// held is a terminal the host holds: a program with its screen. The host reads the program always,
// watched or not, so that it never waits on a full pipe; its questions are answered here, and nowhere
// else. Drawing a long scrollback or breaking its lines anew takes a while, with the screen's lock
// held: errands do it, and nobody else waits for that lock but the program.
type held struct {
	id     uint32
	label  string
	about  string
	crewed bool   // its program is a crew agent, whose codename is the label
	editor string // the token it is known by at the editor address, "" for none (editor.go)
	prog   program

	mu  sync.Mutex // the screen, and what is sent of it: a cut between them is a cut between two bytes
	scr *vt.Screen
	to  *feed // who is shown it

	over atomic.Pointer[int] // its exit code, once it ended

	in   *inputQueue
	jobs *errands
	done chan struct{} // closed once the program is over and all it wrote is on the screen
}

func startTerminal(id uint32, p Plan, start func(pty.Cmd) (program, error)) (*held, error) {
	if p.Rows < 1 || p.Cols < 1 || p.Rows > maxSize || p.Cols > maxSize {
		return nil, errors.New("sessionhost: a terminal of no size")
	}
	var server *agentserver.Server
	if len(p.Server.Argv) > 0 {
		var err error
		if server, err = agentserver.Start(p.Server, p.Dir, append([]string{}, p.Env...)); err != nil {
			return nil, err
		}
	}
	prog, err := start(pty.Cmd{Path: p.Path, Args: p.Args, Env: append([]string{}, p.Env...), Dir: p.Dir, Rows: p.Rows, Cols: p.Cols})
	if err != nil {
		if server != nil {
			server.Stop()
		}
		return nil, err
	}
	if server != nil {
		prog = agentserver.Bind(prog, server)
	}
	t := &held{id: id, label: p.Label, about: p.About, crewed: p.Crew != "", editor: p.Editor, prog: prog, in: newInputQueue(prog), jobs: newErrands(), done: make(chan struct{})}
	t.scr = vt.New(p.Rows, p.Cols, vt.WithReply(func(b []byte) { t.in.add(b) }))
	go t.run()
	go t.jobs.run(t)
	return t, nil
}

// hangUp ends the program, and returns when it is over. Its screen is shown to nobody any more.
func (t *held) hangUp() {
	_ = t.prog.Close()
	<-t.done
	t.jobs.close()
}

func (t *held) run() {
	defer close(t.done)
	buf := make([]byte, 64<<10)
	for {
		n, err := t.prog.Read(buf)
		if n > 0 {
			t.mu.Lock()
			t.scr.Write(buf[:n])
			if t.to != nil {
				t.to.output(buf[:n])
			}
			t.mu.Unlock()
		}
		if err != nil {
			break
		}
	}
	code, _ := t.prog.Wait()
	t.in.close()
	t.mu.Lock()
	t.over.Store(&code)
	if t.to != nil {
		t.to.add(told(kindEnded, t.id, ended{Code: code}))
	}
	t.mu.Unlock()
}

// kind is what the history calls it.
func (t *held) kind() string {
	if t.crewed {
		return "agent"
	}
	return "terminal"
}

func (t *held) info() Terminal {
	i := Terminal{ID: t.id, Label: t.label, About: t.about}
	if code := t.over.Load(); code != nil {
		i.Ended, i.Code = true, *code
	}
	return i
}

// show sends the terminal to f from now on, its screen first.
func (t *held) show(f *feed) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.to = f
	f.restart()
}

// draw gives f the screen as it is now. What is written after it is sent after it: both are decided
// under the terminal's lock.
func (t *held) draw(f *feed) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.to != f || !f.wantsScreen() {
		return
	}
	rows, cols := t.scr.Size()
	f.drawn(screenFrame(t.id, rows, cols, t.scr.Snapshot()))
}

// resize changes the program's terminal and the screen, and says so among what is sent. A program that
// is over keeps its screen's size.
func (t *held) resize(rows, cols int) {
	if rows < 1 || cols < 1 || rows > maxSize || cols > maxSize {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if r, c := t.scr.Size(); t.over.Load() != nil || r == rows && c == cols {
		return
	}
	if t.prog.Resize(rows, cols) != nil {
		return // the program is at the size it was, and so is the screen
	}
	t.scr.Resize(rows, cols)
	if t.to != nil {
		t.to.add(told(kindSized, t.id, size{Rows: rows, Cols: cols}))
	}
}

// errands do what takes a while with a terminal, one after another, the last wish of each kind: who
// asks never waits. So a key typed right after a change of size may reach the program before it.
type errands struct {
	mu   sync.Mutex
	size *size
	show *feed
	draw *feed
	wake chan struct{} // holds one: there is something to do
	quit chan struct{}
	over bool // quit is closed: what is asked now is done by itself
}

func newErrands() *errands {
	return &errands{wake: make(chan struct{}, 1), quit: make(chan struct{})}
}

func (e *errands) ask(t *held, fn func(e *errands)) {
	e.mu.Lock()
	fn(e)
	over := e.over
	e.mu.Unlock()
	if over { // a window may still wait for the screen of a terminal that was closed, and for its end after that
		go e.do(t)
		return
	}
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *errands) run(t *held) {
	for {
		select {
		case <-e.wake:
		case <-e.quit:
			e.do(t) // what was asked before
			return
		}
		e.do(t)
	}
}

func (e *errands) do(t *held) {
	e.mu.Lock()
	s, show, draw := e.size, e.show, e.draw
	e.size, e.show, e.draw = nil, nil, nil
	e.mu.Unlock()
	if s != nil {
		t.resize(s.Rows, s.Cols)
	}
	if show != nil {
		t.show(show)
	}
	if draw != nil {
		t.draw(draw)
	}
}

// close ends the goroutine they are done on, after what was asked by then.
func (e *errands) close() {
	e.mu.Lock()
	e.over = true
	e.mu.Unlock()
	close(e.quit)
}

// feed is what waits to be sent of one terminal to one window. restart, output, add and drawn are
// called with the terminal's lock held, so its order is the screen's.
type feed struct {
	t     *held
	ready func() // says that something waits
	most  int    // bytes that wait, at most

	mu     sync.Mutex
	frames []frame
	bytes  int
	anew   bool // the screen is to be sent, and nothing before it
	over   *frame
	off    bool // the window is sent no more
}

// restart drops what waits: the screen takes its place, as it is when it is sent.
func (f *feed) restart() {
	f.mu.Lock()
	f.frames, f.bytes, f.anew = nil, 0, true
	if code := f.t.over.Load(); code != nil {
		e := told(kindEnded, f.t.id, ended{Code: *code})
		f.over = &e
	}
	f.mu.Unlock()
	f.ready()
}

func (f *feed) output(b []byte) {
	f.add(frame{kind: kindOutput, term: f.t.id, body: append([]byte(nil), b...)})
}

func (f *feed) add(fr frame) {
	f.mu.Lock()
	switch {
	case f.off:
	case fr.kind == kindEnded: // after everything, a screen that is still to come too
		f.over = &fr
	case f.anew: // it will be on the screen
	case f.bytes+len(fr.body) > f.most:
		f.frames, f.bytes, f.anew = nil, 0, true
	default:
		f.frames = append(f.frames, fr)
		f.bytes += len(fr.body)
	}
	f.mu.Unlock()
	f.ready()
}

// drop has nothing more sent.
func (f *feed) drop() {
	f.mu.Lock()
	f.frames, f.bytes, f.anew, f.over, f.off = nil, 0, false, nil, true
	f.mu.Unlock()
}

func (f *feed) wantsScreen() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.anew && !f.off
}

func (f *feed) drawn(fr frame) {
	f.mu.Lock()
	if !f.off {
		f.frames, f.bytes, f.anew = []frame{fr}, len(fr.body), false
	}
	f.mu.Unlock()
	f.ready()
}

// next is the next frame to send, or false when none waits. A screen is drawn only now that the window
// can take it, as it is by then, and f is ready again once it is.
func (f *feed) next() (frame, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.anew {
		f.t.jobs.ask(f.t, func(e *errands) { e.draw = f })
		return frame{}, false
	}
	if len(f.frames) > 0 {
		fr := f.frames[0]
		f.frames[0] = frame{}
		f.frames = f.frames[1:]
		f.bytes -= len(fr.body)
		return fr, true
	}
	if f.over != nil {
		fr := *f.over
		f.over = nil
		return fr, true
	}
	return frame{}, false
}

// inputQueue hands a program its input in order, off everybody's lock: a program that doesn't read
// holds up nobody. What doesn't fit is dropped, whole.
type inputQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	waits  [][]byte
	bytes  int
	closed bool
}

func newInputQueue(p program) *inputQueue {
	q := &inputQueue{}
	q.cond = sync.NewCond(&q.mu)
	go func() {
		for {
			q.mu.Lock()
			for len(q.waits) == 0 && !q.closed {
				q.cond.Wait()
			}
			if q.closed {
				q.mu.Unlock()
				return
			}
			b := q.waits[0]
			q.waits[0] = nil
			q.waits = q.waits[1:]
			q.bytes -= len(b)
			q.mu.Unlock()
			_, _ = p.Write(b) // a program that is over takes none; its end is told by its reader
		}
	}()
	return q
}

func (q *inputQueue) add(b []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.bytes+len(b) > maxInput {
		return
	}
	q.waits = append(q.waits, append([]byte(nil), b...))
	q.bytes += len(b)
	q.cond.Signal()
}

func (q *inputQueue) close() {
	q.mu.Lock()
	q.closed, q.waits, q.bytes = true, nil, 0
	q.cond.Signal()
	q.mu.Unlock()
}
