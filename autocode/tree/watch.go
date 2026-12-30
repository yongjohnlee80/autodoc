package tree

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/yongjohnlee80/golib/vfs"
	"github.com/yongjohnlee80/golib/vfs/local"
)

const (
	// settle is how long a folder is quiet before it is read again: a checkout is one reading.
	settle = 200 * time.Millisecond
	// poll is how often a folder is looked at where the system has no watch.
	poll = 2 * time.Second
)

// watch is a folder being watched, for things that come and go in it. A nil one watches nothing.
type watch struct {
	events <-chan vfs.Event
	cancel context.CancelFunc
	fsys   io.Closer
	once   sync.Once
}

// watchFolder watches the folder at path, until end or ctx; nil when it cannot be watched, and the
// folder is then as it was read.
func watchFolder(ctx context.Context, path string) *watch {
	fsys, err := local.New(path, local.RootPerOperation())
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	var events <-chan vfs.Event
	if w, ok := vfs.FS(fsys).(vfs.Watcher); ok { // not on every system
		events, err = w.Watch(ctx, ".")
	}
	if events == nil {
		events, err = vfs.Poll(ctx, fsys, ".", poll)
	}
	if err != nil {
		cancel()
		_ = fsys.Close()
		return nil
	}
	return &watch{events: events, cancel: cancel, fsys: fsys}
}

// wait answers true once something came or went and the folder is quiet again, and false when the
// watch is over.
func (w *watch) wait() bool {
	var quiet <-chan time.Time
	for {
		select {
		case e, ok := <-w.events:
			if !ok {
				return false
			}
			if e.Op != vfs.OpWrite { // a file written is the same row
				// NOTE: timed, since nothing says that a checkout or a build is done with the folder.
				quiet = time.After(settle)
			}
		case <-quiet:
			return true
		}
	}
}

// end releases the watch. It is safe to call twice, and on a nil one.
func (w *watch) end() {
	if w == nil {
		return
	}
	w.once.Do(func() {
		w.cancel()
		go func() { // the driver is the watch's until its events end
			for range w.events {
			}
			_ = w.fsys.Close()
		}()
	})
}
