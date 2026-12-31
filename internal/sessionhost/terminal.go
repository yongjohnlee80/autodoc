package sessionhost

import (
	"errors"
	"sync"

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

// held is a terminal the host holds: a program with its screen. The host reads the program always, watched or not, so that
// it never waits on a full pipe; its questions are answered here, and nowhere else.
type held struct {
	id    uint32
	label string
	prog  program

	mu    sync.Mutex // the screen, and what is sent of it: a cut between them is a cut between two bytes
	scr   *vt.Screen
	to    *feed // who is shown it
	ended bool
	code  int

	in   *inputQueue
	done chan struct{} // closed once the program is over and all it wrote is on the screen
}

func startTerminal(id uint32, p Plan, start func(pty.Cmd) (program, error)) (*held, error) {
	if p.Rows < 1 || p.Cols < 1 || p.Rows > maxSize || p.Cols > maxSize {
		return nil, errors.New("sessionhost: a terminal of no size")
	}
	prog, err := start(pty.Cmd{Path: p.Path, Args: p.Args, Env: append([]string{}, p.Env...), Dir: p.Dir, Rows: p.Rows, Cols: p.Cols})
	if err != nil {
		return nil, err
	}
	t := &held{id: id, label: p.Label, prog: prog, in: newInputQueue(prog), done: make(chan struct{})}
	t.scr = vt.New(p.Rows, p.Cols, vt.WithReply(func(b []byte) { t.in.add(b) }))
	go t.run()
	return t, nil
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
	t.ended, t.code = true, code
	if t.to != nil {
		t.to.add(told(kindEnded, t.id, ended{Code: code}))
	}
	t.mu.Unlock()
}

func (t *held) info() Terminal {
	t.mu.Lock()
	defer t.mu.Unlock()
	return Terminal{ID: t.id, Label: t.label, Ended: t.ended, Code: t.code}
}

// show sends the terminal to f from now on, its screen first; nil shows it to nobody.
func (t *held) show(f *feed) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.to = f
	if f != nil {
		f.restart()
	}
}

// resize changes the program's terminal and the screen, and says so among what is sent. A program that
// is over keeps its screen's size.
func (t *held) resize(rows, cols int) {
	if rows < 1 || cols < 1 || rows > maxSize || cols > maxSize {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if r, c := t.scr.Size(); t.ended || r == rows && c == cols {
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

// feed is what waits to be sent of one terminal to one window. All but next is called with the
// terminal's lock held, so its order is the screen's.
type feed struct {
	t     *held
	ready func() // says that something waits
	most  int    // bytes that wait, at most

	mu     sync.Mutex
	frames []frame
	bytes  int
	anew   bool // the screen is to be sent, and nothing before it
	over   *frame
}

// restart drops what waits: the screen takes its place, as it is when it is sent.
func (f *feed) restart() {
	f.mu.Lock()
	f.frames, f.bytes, f.anew = nil, 0, true
	if f.t.ended {
		e := told(kindEnded, f.t.id, ended{Code: f.t.code})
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

// next is the next frame to send, or false when none waits.
func (f *feed) next() (frame, bool) {
	f.mu.Lock()
	anew := f.anew
	f.mu.Unlock()
	if anew {
		return f.screen(), true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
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

// screen is the terminal's screen now. What is written after it is sent after it: both are decided
// under the terminal's lock.
func (f *feed) screen() frame {
	f.t.mu.Lock()
	defer f.t.mu.Unlock()
	rows, cols := f.t.scr.Size()
	draw := f.t.scr.Snapshot()
	f.mu.Lock()
	f.anew = false
	f.mu.Unlock()
	return screenFrame(f.t.id, rows, cols, draw)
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
