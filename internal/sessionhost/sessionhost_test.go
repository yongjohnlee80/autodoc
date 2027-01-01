package sessionhost

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yongjohnlee80/golib/tui/pty"
	"github.com/yongjohnlee80/golib/tui/vt"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

// play is a program that a test plays: what it prints, and what it was told.
type play struct {
	r      *io.PipeReader
	w      *io.PipeWriter
	mu     sync.Mutex
	typed  strings.Builder
	sizes  []string
	closed bool
	once   sync.Once
	over   chan struct{}
	code   int
}

func newPlay() *play {
	r, w := io.Pipe()
	return &play{r: r, w: w, over: make(chan struct{})}
}

func (p *play) print(s string)             { _, _ = io.WriteString(p.w, s) }
func (p *play) Read(b []byte) (int, error) { return p.r.Read(b) }
func (p *play) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.typed.Write(b)
	return len(b), nil
}
func (p *play) got() string { p.mu.Lock(); defer p.mu.Unlock(); return p.typed.String() }
func (p *play) Resize(rows, cols int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sizes = append(p.sizes, fmt.Sprint(rows, "x", cols))
	return nil
}
func (p *play) exit(code int) {
	p.once.Do(func() { p.code = code; _ = p.w.Close(); close(p.over) })
}
func (p *play) Wait() (int, error) { <-p.over; return p.code, nil }
func (p *play) Close() error {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.exit(129)
	return nil
}
func (p *play) hungUp() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.closed }

// stage is a host whose programs are played.
type stage struct {
	t     *testing.T
	h     *Host
	addr  string
	plays chan *play
	over  chan struct{} // closed once Serve returned
}

// newStage serves it. before is done to it first, while nothing of it runs.
func newStage(t *testing.T, o Options, before ...func(*Host)) *stage {
	t.Helper()
	dir, err := os.MkdirTemp("", "s") // short, without the test's name: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s := &stage{t: t, plays: make(chan *play, 16), over: make(chan struct{}), addr: filepath.Join(dir, "s")}
	o.Session, o.Product = "s1", "autodoc"
	if o.start == nil {
		o.start = func(pty.Cmd) (program, error) { p := newPlay(); s.plays <- p; return p, nil }
	}
	s.h = New(o)
	for _, do := range before {
		do(s.h)
	}
	ln, err := net.Listen("unix", s.addr)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.h.Serve(ln); close(s.over) }()
	t.Cleanup(func() { s.h.end("by the user"); s.wait("the host's end", s.over) })
	return s
}

func (s *stage) wait(what string, c <-chan struct{}) {
	s.t.Helper()
	select {
	case <-c:
	case <-time.After(10 * time.Second):
		s.t.Fatalf("never: %s", what)
	}
}

func (s *stage) until(what string, ok func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			s.t.Fatalf("never: %s", what)
		}
	}
}

func (s *stage) dial() net.Conn {
	s.t.Helper()
	c, err := net.Dial("unix", s.addr)
	if err != nil {
		s.t.Fatal(err)
	}
	return c
}

func (s *stage) window(takeover bool, letGo func()) *Window {
	s.t.Helper()
	w, err := Attach(s.dial(), "autodoc", takeover, letGo)
	if err != nil {
		s.t.Fatal(err)
	}
	return w
}

var plan = Plan{Label: "an agent", Path: "agent", Rows: 6, Cols: 30}

func (s *stage) open(w *Window) (*Mirror, *play) {
	s.t.Helper()
	m, err := w.Open(plan)
	if err != nil {
		s.t.Fatal(err)
	}
	return m, <-s.plays
}

// watch draws a mirror's frames as golib's Terminal does, and answers the screen as text.
type watch struct {
	mu  sync.Mutex
	scr *vt.Screen
	end chan struct{}
}

func watching(m *Mirror) *watch {
	w := &watch{scr: vt.New(1, 1), end: make(chan struct{})}
	go func() {
		defer close(w.end)
		for {
			f, err := m.Next()
			if err != nil {
				return
			}
			w.mu.Lock()
			switch f.Kind {
			case terminal.TerminalFrameScreen:
				w.scr = vt.New(f.Rows, f.Cols)
				w.scr.Write(f.Bytes)
			case terminal.TerminalFrameOutput:
				w.scr.Write(f.Bytes)
			case terminal.TerminalFrameSize:
				w.scr.Resize(f.Rows, f.Cols)
			}
			w.mu.Unlock()
		}
	}()
	return w
}

func (w *watch) shows() string { w.mu.Lock(); defer w.mu.Unlock(); return string(w.scr.Snapshot()) }

// keeps is the host's own screen of a terminal.
func (s *stage) keeps(id uint32) string {
	s.h.mu.Lock()
	t := s.h.terminals[id]
	s.h.mu.Unlock()
	if t == nil {
		return "none"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.scr.Snapshot())
}

// TestAProgramOutlivesItsWindows: it goes on when its window leaves, when it crashes, and when one
// closes its terminals as it ends; and the next one sees what it wrote meanwhile.
func TestAProgramOutlivesItsWindows(t *testing.T) {
	for name, go_ := range map[string]func(*Window, *Mirror){
		"it leaves":   func(w *Window, m *Mirror) { w.Leave(); _ = m.Close() },
		"it crashes":  func(w *Window, _ *Mirror) { _ = w.conn.Close() },
		"both, twice": func(w *Window, m *Mirror) { w.Leave(); w.Leave(); _ = m.Close(); _ = m.Close(); _ = w.conn.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			s := newStage(t, Options{})
			w := s.window(false, nil)
			m, p := s.open(w)
			p.print("before\r\n")
			go_(w, m)
			s.wait("the window's end", w.Done())
			if code, err := m.Wait(); err == nil {
				t.Errorf("the mirror says that the program ended with %d", code)
			}
			s.until("the host without a window", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return s.h.at == nil })
			p.print("meanwhile\r\n\x1b[3")
			next := s.window(false, nil)
			ts := next.Terminals()
			if len(ts) != 1 || ts[0].ID != m.ID() || ts[0].Label != "an agent" || ts[0].Ended {
				t.Fatalf("the next window finds %+v", ts)
			}
			seen := watching(next.Show(ts[0].ID))
			p.print("1mafter")
			s.until("the host's screen", func() bool { return seen.shows() == s.keeps(m.ID()) && strings.Contains(seen.shows(), "after") })
			if all := seen.shows(); !strings.Contains(all, "before") || !strings.Contains(all, "meanwhile") {
				t.Errorf("it shows %q", all)
			}
			if p.hungUp() {
				t.Error("the program was hung up")
			}
		})
	}
}

// TestWhatAWindowShowsIsTheHostsScreen, through output without rest, sizes, several terminals, and a
// window too slow to follow; and a question is answered once, by the host.
func TestWhatAWindowShowsIsTheHostsScreen(t *testing.T) {
	for seed := range 4 {
		s := newStage(t, Options{behind: 3000}) // it falls behind all the time
		r := rand.New(rand.NewPCG(uint64(seed), 7))
		w := s.window(false, nil)
		var ms []*Mirror
		var ps []*play
		var seen []*watch
		for range 3 {
			m, p := s.open(w)
			ms, ps, seen = append(ms, m), append(ps, p), append(seen, watching(m))
		}
		for i := range 300 {
			k := r.IntN(3)
			switch r.IntN(12) {
			case 0:
				_ = ms[k].Resize(3+r.IntN(10), 8+r.IntN(60))
			case 1:
				seen[k] = watching(w.Show(ms[k].ID()))
			case 2:
				ps[k].print(strings.Repeat("a lot at once 日本 ", 300))
			default:
				ps[k].print(fmt.Sprintf("\x1b[3%dm%d e\u0301 한 wraps along %d\r\n", i%8, seed, i))
			}
		}
		for k := range ms {
			ps[k].print("\x1b[6n")
			s.until("the host's screen", func() bool { return seen[k].shows() == s.keeps(ms[k].ID()) })
			s.until("the answer", func() bool { return strings.Contains(ps[k].got(), "R") })
			if n := strings.Count(ps[k].got(), "\x1b["); n != 1 {
				t.Errorf("seed %d: one question had %d answers: %q", seed, n, ps[k].got())
			}
		}
		w.Leave()
	}
}

// TestASlowWindowHoldsUpNobody: one that reads nothing at all. The program writes on, and whoever
// takes the session sees all of it.
func TestASlowWindowHoldsUpNobody(t *testing.T) {
	s := newStage(t, Options{LetGo: 50 * time.Millisecond, behind: 100 << 10})
	c := s.dial()
	_, _ = c.Write(told(kindHello, 0, hello{Protocol: Protocol, Product: "autodoc"}).append(nil))
	_, _ = c.Write(told(kindOpen, 0, opening{No: 1, Plan: plan}).append(nil))
	p := <-s.plays
	_, _ = c.Write(frame{kind: kindShow, term: 1}.append(nil))
	wrote := make(chan struct{})
	go func() {
		for i := range 2000 {
			p.print(strings.Repeat("0123456789", 100) + fmt.Sprint(i, "\r\n"))
		}
		close(wrote)
	}()
	s.wait("2 MB written while nobody reads", wrote)
	w := s.window(true, nil)
	if !w.Unanswered() {
		t.Error("the slow window is said to have let go")
	}
	seen := watching(w.Show(1))
	s.until("the end of it", func() bool { return seen.shows() == s.keeps(1) && strings.Contains(seen.shows(), "1999") })
	_ = c.Close()
}

// TestOneWindowAtATime: another is refused, and may take the session over. The old one lets go before
// the new one has it, and from then on nothing of the old one's reaches a program.
func TestOneWindowAtATime(t *testing.T) {
	s := newStage(t, Options{})
	var letGo atomic.Bool
	old := s.window(false, func() { time.Sleep(30 * time.Millisecond); letGo.Store(true) })
	m, p := s.open(old)
	_, _ = m.Write([]byte("old"))
	s.until("what was typed", func() bool { return p.got() == "old" })
	if _, err := Attach(s.dial(), "autodoc", false, nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second window: %v", err)
	}

	stop := make(chan struct{})
	var typing sync.WaitGroup
	typing.Add(1)
	go func() { // the old window types all the while, straight onto its connection
		defer typing.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := old.conn.Write(frame{kind: kindInput, term: m.ID(), body: []byte("x")}.append(nil)); err != nil {
				return
			}
		}
	}()
	now := s.window(true, nil)
	if !letGo.Load() {
		t.Error("the new window had the session before the old one let go")
	}
	if now.Unanswered() {
		t.Error("the old window is said not to have answered")
	}
	next := now.Show(m.ID())
	_, _ = next.Write([]byte("|new"))
	s.until("the new window's typing", func() bool { return strings.Contains(p.got(), "|new") })
	time.Sleep(20 * time.Millisecond)
	close(stop)
	typing.Wait()
	if _, after, _ := strings.Cut(p.got(), "|new"); after != "" {
		t.Errorf("after the takeover the old window typed %q", after)
	}
	s.wait("the old window's end", old.Done())
	if !errors.Is(old.Err(), ErrTaken) {
		t.Errorf("the old window says %v", old.Err())
	}
	if _, err := m.Wait(); !errors.Is(err, ErrTaken) {
		t.Errorf("its mirror says %v", err)
	}
	_ = m.Close()
	if p.hungUp() {
		t.Error("the program was hung up by a window that has nothing to say")
	}
}

// TestManyWindowsWantIt at once: one has it at any time, and the last to come has it in the end.
func TestManyWindowsWantIt(t *testing.T) {
	s := newStage(t, Options{})
	first := s.window(false, nil)
	m, p := s.open(first)
	var have atomic.Int32
	have.Store(1)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var all []*Window
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w, err := Attach(s.dial(), "autodoc", true, nil)
			if err != nil {
				t.Errorf("window %d: %v", i, err)
				return
			}
			mu.Lock()
			all = append(all, w)
			mu.Unlock()
		}()
	}
	wg.Wait()
	s.until("one window that is left", func() bool {
		n := 0
		for _, w := range all {
			if w.Err() == nil {
				n++
			}
		}
		return n == 1
	})
	for _, w := range all {
		if w.Err() == nil {
			_, _ = w.Show(m.ID()).Write([]byte("mine"))
		}
	}
	s.until("its typing", func() bool { return p.got() == "mine" })
}

// TestAStartOvertakenByATakeover is hung up again, and is none of the session's.
func TestAStartOvertakenByATakeover(t *testing.T) {
	begun, go_ := make(chan struct{}), make(chan struct{})
	p := newPlay()
	s := newStage(t, Options{start: func(pty.Cmd) (program, error) { close(begun); <-go_; return p, nil }})
	old := s.window(false, nil)
	answered := make(chan error, 1)
	go func() { _, err := old.Open(plan); answered <- err }()
	s.wait("the start", begun)
	now := s.window(true, nil)
	close(go_)
	s.until("the hang-up", p.hungUp)
	if err := <-answered; !errors.Is(err, ErrTaken) {
		t.Errorf("the old window's start: %v", err)
	}
	if ts := now.Terminals(); len(ts) != 0 {
		t.Errorf("the session has %+v", ts)
	}
}

// TestAStartThatTheEndOvertakes is hung up before the host is over.
func TestAStartThatTheEndOvertakes(t *testing.T) {
	begun, go_ := make(chan struct{}), make(chan struct{})
	p := &slowPlay{play: newPlay()}
	s := newStage(t, Options{start: func(pty.Cmd) (program, error) { close(begun); <-go_; return p, nil }})
	w := s.window(false, nil)
	go func() { _, _ = w.Open(plan) }()
	s.wait("the start", begun)
	w.End() // it is heard though the start is under way
	s.wait("the end's beginning", s.h.done)
	select {
	case <-s.over:
		t.Error("the host is over with a start under way")
	case <-time.After(50 * time.Millisecond):
	}
	close(go_)
	s.wait("the host's end", s.over)
	if !p.hungUp() {
		t.Error("the program is left")
	}
}

// slowPlay takes a while to be hung up, as one that ignores it does.
type slowPlay struct{ *play }

func (p *slowPlay) Close() error { time.Sleep(50 * time.Millisecond); return p.play.Close() }

// TestTheEndOfAClosedTerminal is told to a window that still wants its screen, and to one that shows
// a terminal the host doesn't have.
func TestTheEndOfAClosedTerminal(t *testing.T) {
	for i := range 40 {
		p := newPlay()
		h, err := startTerminal(1, plan, func(pty.Cmd) (program, error) { return p, nil })
		if err != nil {
			t.Fatal(err)
		}
		ready := make(chan struct{}, 100)
		f := &feed{t: h, most: 100, ready: func() { ready <- struct{}{} }}
		h.show(f) // it wants its screen, and nobody has asked for one yet
		h.hangUp()
		if i%2 == 0 {
			time.Sleep(time.Millisecond) // for the errands' goroutine to be over
		}
		for told := false; !told; {
			if fr, ok := f.next(); ok {
				told = fr.kind == kindEnded
				continue
			}
			select {
			case <-ready:
			case <-time.After(5 * time.Second):
				t.Fatal("the end is never told")
			}
		}
	}
	for range 40 { // what was asked before the close, and not looked at by then
		h, err := startTerminal(1, plan, func(pty.Cmd) (program, error) { return newPlay(), nil })
		if err != nil {
			t.Fatal(err)
		}
		f := &feed{t: h, most: 100, ready: func() {}}
		h.show(f)
		e := newErrands()
		e.ask(h, func(e *errands) { e.draw = f })
		e.close()
		e.run(h)
		if f.wantsScreen() {
			t.Fatal("a screen that was asked for before the close is not drawn")
		}
		h.hangUp()
	}
	s := newStage(t, Options{})
	w := s.window(false, nil)
	over := make(chan struct{})
	go func() { _, _ = w.Show(77).Wait(); close(over) }()
	s.wait("the end of a terminal that isn't there", over)
}

// TestAPlansBytes arrive as they are, text or not.
func TestAPlansBytes(t *testing.T) {
	was := Plan{Label: "l", Path: "/a\xffb", Args: []string{"", "\xfe\x00"}, Env: []string{"A=\x80"}, Dir: "/d\xc3", Rows: 2, Cols: 3}
	var is opening
	if err := told(kindOpen, 0, opening{No: 4, Plan: was}).read(&is); err != nil || is.No != 4 || !reflect.DeepEqual(is.Plan, was) {
		t.Errorf("%+v arrived as %+v, %v", was, is, err)
	}
}

// TestWhoIsRefused, and that nobody's session is touched by it.
func TestWhoIsRefused(t *testing.T) {
	s := newStage(t, Options{})
	if _, err := Attach(s.dial(), "autocode", true, nil); !errors.Is(err, ErrProduct) {
		t.Errorf("another product: %v", err)
	}
	c := s.dial()
	_, _ = c.Write(told(kindHello, 0, hello{Protocol: Protocol + 1, Product: "autodoc"}).append(nil))
	f, err := readFrame(c)
	var no refusal
	if err != nil || f.kind != kindRefused || f.read(&no) != nil || no != (refusal{Code: refusedProtocol, Min: MinProtocol, Max: Protocol}) {
		t.Errorf("a protocol it doesn't speak: %+v %+v %v", f, no, err)
	}
	for _, junk := range []string{"GET / HTTP/1.1\r\n\r\n", "\x01\x00\x00\x00\x00\xff\xff\xff\xff", "\x41\x00\x00\x00\x00\x00\x00\x00\x00"} {
		c := s.dial()
		_, _ = c.Write([]byte(junk))
		if f, err := readFrame(c); err == nil {
			t.Errorf("%q was answered with %+v", junk, f)
		}
	}
	w := s.window(false, nil)
	if _, err := w.Open(Plan{Path: "x"}); err == nil {
		t.Error("a terminal of no size was opened")
	}
	if m, _ := s.open(w); m.ID() == 0 {
		t.Error("the window can't open after a refusal")
	}
}

// TestAProgramsEnd: told after all it wrote, to a window that comes later too, until it is closed.
func TestAProgramsEnd(t *testing.T) {
	s := newStage(t, Options{})
	w := s.window(false, nil)
	m, p := s.open(w)
	seen := watching(m)
	p.print("last words")
	p.exit(7)
	if code, err := m.Wait(); code != 7 || err != nil {
		t.Errorf("it ended with %d, %v", code, err)
	}
	s.wait("the last frame", seen.end)
	if !strings.Contains(seen.shows(), "last words") {
		t.Errorf("it shows %q", seen.shows())
	}
	w.Leave()
	s.until("the host without a window", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return s.h.at == nil })
	w = s.window(false, nil)
	if ts := w.Terminals(); len(ts) != 1 || !ts[0].Ended || ts[0].Code != 7 {
		t.Fatalf("the next window finds %+v", ts)
	}
	m = w.Show(m.ID())
	seen = watching(m)
	if code, _ := m.Wait(); code != 7 {
		t.Errorf("then it ended with %d", code)
	}
	s.wait("the last frame", seen.end)
	if !strings.Contains(seen.shows(), "last words") {
		t.Errorf("then it shows %q", seen.shows())
	}
	_ = m.Close()
	s.until("the terminal forgotten", func() bool { return s.keeps(m.ID()) == "none" })
}

// TestAHostEnds when it is told to, with all its programs; and when it keeps nothing and nobody comes,
// but not while a program runs.
func TestAHostEnds(t *testing.T) {
	s := newStage(t, Options{})
	w := s.window(false, nil)
	_, p := s.open(w)
	_, q := s.open(w)
	w.End()
	s.wait("the host's end", s.over)
	if !p.hungUp() || !q.hungUp() {
		t.Error("a program was left")
	}

	s = newStage(t, Options{})
	w = s.window(false, nil)
	_, p = s.open(w)
	w.Leave()
	c := s.dial()
	_, _ = c.Write(frame{kind: kindEnd}.append(nil)) // from whoever may, whatever protocol it speaks
	s.wait("the host's end", s.over)
	if !p.hungUp() {
		t.Error("a program was left")
	}

	s = newStage(t, Options{Lonely: 40 * time.Millisecond})
	w = s.window(false, nil)
	_, p = s.open(w)
	time.Sleep(80 * time.Millisecond)
	w.Leave()
	select {
	case <-s.over:
		t.Fatal("it ended with a program that runs")
	case <-time.After(150 * time.Millisecond):
	}
	p.exit(0)
	s.wait("the end of a host that keeps nothing", s.over)
}

// TestWhatWaitsForASlowWindow is bounded: past it the frames are given up for the screen, and the
// program's end comes after that screen.
func TestWhatWaitsForASlowWindow(t *testing.T) {
	p := newPlay()
	h, err := startTerminal(1, plan, func(pty.Cmd) (program, error) { return p, nil })
	if err != nil {
		t.Fatal(err)
	}
	h.jobs.close()
	h.jobs = newErrands() // nobody does these: this test alone draws the screen
	f := &feed{t: h, most: 100, ready: func() {}}
	h.show(f)
	drawn := func() frame { // as its errands do once next asked
		if _, ok := f.next(); ok {
			t.Fatal("a frame comes before the screen")
		}
		h.draw(f)
		fr, _ := f.next()
		return fr
	}
	if fr := drawn(); fr.kind != kindScreen {
		t.Fatalf("first comes a frame of kind %d", fr.kind)
	}
	p.print(strings.Repeat("a", 90))
	p.print(strings.Repeat("b", 90))
	p.print("last")
	p.exit(3)
	<-h.done
	f.mu.Lock()
	waits := f.bytes
	f.mu.Unlock()
	if waits > 100 {
		t.Errorf("%d bytes wait", waits)
	}
	last := drawn()
	kinds := []kind{last.kind}
	for {
		fr, ok := f.next()
		if !ok {
			break
		}
		kinds = append(kinds, fr.kind)
	}
	if len(kinds) != 2 || kinds[0] != kindScreen || kinds[1] != kindEnded || !strings.Contains(string(last.body), "last") {
		t.Errorf("then come frames of kinds %v, the screen %.80q", kinds, last.body)
	}
}

// TestTheOldWindowIsSentNoMore from the moment that it is asked to let go: what it has yet to do is not
// to be mixed with news of a session that is not its own.
func TestTheOldWindowIsSentNoMore(t *testing.T) {
	s := newStage(t, Options{LetGo: 5 * time.Second})
	asked, go_ := make(chan struct{}), make(chan struct{})
	old := s.window(false, func() { close(asked); <-go_ })
	m, p := s.open(old)
	seen := watching(m)
	p.print("before")
	s.until("what was before", func() bool { return strings.Contains(seen.shows(), "before") })
	taken := make(chan *Window)
	go func() { w, _ := Attach(s.dial(), "autodoc", true, nil); taken <- w }()
	s.wait("the asking", asked)
	p.print("after")
	_, _ = m.Write([]byte("typed late"))
	s.until("the host's screen", func() bool { return strings.Contains(s.keeps(m.ID()), "after") })
	time.Sleep(20 * time.Millisecond)
	if strings.Contains(seen.shows(), "after") {
		t.Error("the old window is still shown the session")
	}
	if got := p.got(); got != "" {
		t.Errorf("the old window still typed %q", got)
	}
	close(go_)
	if w := <-taken; w == nil || w.Unanswered() {
		t.Error("the new window did not get the session as it should")
	}
}

// TestATerminalThatIsBusy, its screen being drawn or changing its size for as long as that takes, holds
// up no other: neither what is typed, nor what is shown, nor a list, nor a change of windows.
func TestATerminalThatIsBusy(t *testing.T) {
	s := newStage(t, Options{})
	w := s.window(false, nil)
	busy, _ := s.open(w)
	m, p := s.open(w)
	seen := watching(m)
	s.h.mu.Lock()
	screen := &s.h.terminals[busy.ID()].mu
	s.h.mu.Unlock()
	screen.Lock()
	unlock := sync.OnceFunc(screen.Unlock)
	defer unlock()
	_ = busy.Resize(10, 10)
	w.Show(busy.ID())
	_, _ = m.Write([]byte("typed"))
	s.until("the other's typing", func() bool { return p.got() == "typed" })
	p.print("shown")
	s.until("the other's output", func() bool { return strings.Contains(seen.shows(), "shown") })
	next := s.window(true, nil)
	if n := len(next.Terminals()); n != 2 {
		t.Errorf("the next window finds %d terminals", n)
	}
	unlock()
	again := watching(next.Show(busy.ID()))
	s.until("the busy one's screen", func() bool { return again.shows() == s.keeps(busy.ID()) })

	// a window that fell behind waits for a screen, and what draws it waits for the lock
	seen = watching(next.Show(m.ID()))
	s.h.mu.Lock()
	kept := s.h.terminals[busy.ID()]
	s.h.mu.Unlock()
	kept.mu.Lock()
	defer kept.mu.Unlock()
	kept.to.mu.Lock()
	kept.to.anew = true
	kept.to.mu.Unlock()
	kept.to.ready()
	p.print("again")
	s.until("the other's output beside it", func() bool { return strings.Contains(seen.shows(), "again") })
}

// TestAFeedThatIsDropped keeps nothing, of what is written and of screens that were asked for.
func TestAFeedThatIsDropped(t *testing.T) {
	p := newPlay()
	h, err := startTerminal(1, plan, func(pty.Cmd) (program, error) { return p, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer h.hangUp()
	old, next := &feed{t: h, most: 1000, ready: func() {}}, &feed{t: h, most: 1000, ready: func() {}}
	h.show(old)
	h.show(next)
	h.draw(old)
	if len(old.frames) != 0 {
		t.Error("a feed that another took the place of is drawn")
	}
	h.draw(next)
	next.drop()
	h.mu.Lock()
	next.output([]byte("more"))
	h.mu.Unlock()
	if len(next.frames) != 0 {
		t.Error("a dropped feed keeps what is written")
	}
}

// TestAProgramThatDoesNotRead holds up nobody's typing elsewhere, and not the window.
func TestAProgramThatDoesNotRead(t *testing.T) {
	stuck := &stuckPlay{play: newPlay()}
	other := newPlay()
	next := make(chan program, 2)
	next <- stuck
	next <- other
	s := newStage(t, Options{start: func(pty.Cmd) (program, error) { return <-next, nil }})
	w := s.window(false, nil)
	a, err := w.Open(plan)
	if err != nil {
		t.Fatal(err)
	}
	b, err := w.Open(plan)
	if err != nil {
		t.Fatal(err)
	}
	for range 3000 {
		_, _ = a.Write([]byte(strings.Repeat("k", 1000)))
	}
	_, _ = b.Write([]byte("typed"))
	s.until("the other's typing", func() bool { return other.got() == "typed" })
}

type stuckPlay struct{ *play }

func (p *stuckPlay) Write([]byte) (int, error) { <-p.over; return 0, io.ErrClosedPipe }
