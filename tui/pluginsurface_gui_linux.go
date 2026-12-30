//go:build gui && linux

package tui

import (
	"time"

	"github.com/yongjohnlee80/gio/op/extimage"
	"github.com/yongjohnlee80/golib/gui"
)

// The window's sink for a pixel surface: its gui.Stream. It is Linux's with the surface channel
// that feeds it (pluginsurface_linux.go); the view that draws the stream is pluginsurface_gui.go's.

type streamSink struct{ st *gui.Stream }

func (s streamSink) Push(f *extimage.Frame) surfaceReceipt { return streamReceipt{s.st.Push(f)} }
func (s streamSink) Close()                                { s.st.Close() }

type streamReceipt struct{ r *gui.Receipt }

func (r streamReceipt) Done() <-chan struct{}       { return r.r.Done() }
func (r streamReceipt) Result() (string, time.Time) { return outcomeName(r.r.Outcome()), r.r.When() }

func outcomeName(o gui.Outcome) string {
	switch o {
	case gui.Drawn:
		return "drawn"
	case gui.Superseded:
		return "superseded"
	case gui.NotShown:
		return "not_shown"
	case gui.Unsupported:
		return "unsupported"
	}
	return "closed"
}

// newSurfaceSink is a stream of the window, when there is one: the sink, and the stream its view
// draws.
func (pl *plugins) newSurfaceSink() (surfaceSink, any, bool) {
	b, ok := pl.c.SurfaceBackend().(*gui.Backend)
	if !ok { // a GUI build run as a terminal (--ui): its pictures, where it shows them
		return pl.newCellSurfaceSink()
	}
	st := b.NewStream()
	return streamSink{st}, st, true
}
