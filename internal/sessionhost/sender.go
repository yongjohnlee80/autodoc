package sessionhost

import (
	"errors"
	"io"
	"sync"
)

// errClosed is a sender whose window is gone.
var errClosed = errors.New("sessionhost: the window is gone")

// sender writes to one window: what is said to it first (send), then its terminals' feeds, a frame of
// each in turn, so that one that prints without rest holds up no other. Nobody waits for the window
// but the sender's own goroutine.
type sender struct {
	mu     sync.Mutex
	cond   *sync.Cond
	said   []frame
	feeds  map[uint32]*feed
	turn   []uint32 // the feeds in which something waits
	in     map[uint32]bool
	closed bool
	behind int // how much of a terminal's output waits at most, set before the first feed
}

func newSender(w io.WriteCloser) *sender {
	s := &sender{feeds: map[uint32]*feed{}, in: map[uint32]bool{}}
	s.cond = sync.NewCond(&s.mu)
	go s.run(w)
	return s
}

func (s *sender) send(f frame) {
	s.mu.Lock()
	s.said = append(s.said, f)
	s.cond.Signal()
	s.mu.Unlock()
}

// feed is the window's feed of t, a new one each time it is asked for.
func (s *sender) feed(t *held) *feed {
	f := &feed{t: t, most: s.behind}
	f.ready = func() { s.waits(t.id, f) }
	s.mu.Lock()
	s.feeds[t.id] = f
	s.mu.Unlock()
	return f
}

// drop has nothing more sent of any terminal.
func (s *sender) drop() {
	s.mu.Lock()
	all := s.feeds
	s.feeds, s.turn, s.in = map[uint32]*feed{}, nil, map[uint32]bool{}
	s.mu.Unlock()
	for _, f := range all {
		f.drop()
	}
}

func (s *sender) waits(id uint32, f *feed) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.feeds[id] != f || s.in[id] {
		return
	}
	s.in[id] = true
	s.turn = append(s.turn, id)
	s.cond.Signal()
}

func (s *sender) close() {
	s.mu.Lock()
	s.closed = true
	s.cond.Signal()
	s.mu.Unlock()
}

// next waits for the next frame.
func (s *sender) next() (frame, error) {
	for {
		s.mu.Lock()
		for len(s.said) == 0 && len(s.turn) == 0 && !s.closed {
			s.cond.Wait()
		}
		if len(s.said) > 0 { // the last words of a host are said, closed or not
			f := s.said[0]
			s.said = s.said[1:]
			s.mu.Unlock()
			return f, nil
		}
		if s.closed {
			s.mu.Unlock()
			return frame{}, errClosed
		}
		id := s.turn[0]
		s.turn = s.turn[1:]
		s.in[id] = false // before the look: what is added from now on puts it in turn again
		f := s.feeds[id]
		s.mu.Unlock()
		if f == nil {
			continue
		}
		if fr, ok := f.next(); ok {
			s.waits(id, f) // there may be more
			return fr, nil
		}
	}
}

func (s *sender) run(w io.WriteCloser) {
	var b []byte
	for {
		f, err := s.next()
		if err != nil {
			return
		}
		b = f.append(b[:0])
		if _, err := w.Write(b); err != nil {
			_ = w.Close() // its reader sees it, and lets the attachment go
			return
		}
		if cap(b) > 1<<20 {
			b = nil
		}
	}
}
