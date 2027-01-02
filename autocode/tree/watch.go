package tree

import (
	"context"
	"io"
	"path"
	"path/filepath"
	"runtime"
	"strings"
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

// oneWatch is whether a project is watched whole, by one watch, and not each folder by its own. Windows
// lets no folder be renamed while anything beneath it is held open, a watch's folder too: a watch for
// each folder opened would keep the user from renaming the ones above it. Linux has no watch of a whole
// tree: it is one for each folder in it, opened or not.
const oneWatch = runtime.GOOS == "windows"

// watcher watches a project's folders, for things that come and go in them. Every driver it opens is
// rooted at the project's folder: on Windows the folder a driver is rooted at cannot be deleted while
// the driver looks at it, which it does at each change, and those beneath can.
type watcher struct {
	root  string
	whole bool

	mu   sync.Mutex
	one  *watch            // the watch of the whole project, when it is watched so
	subs map[*watch]string // the folders told from it, by their path under root, with slashes
	over bool              // no more folders are watched
}

func newWatcher(root string, whole bool) *watcher {
	return &watcher{root: root, whole: whole, subs: map[*watch]string{}}
}

// watch is a folder being watched. A nil one watches nothing.
type watch struct {
	events chan vfs.Event // of a folder told from the project's watch; else nil
	driver <-chan vfs.Event
	cancel context.CancelFunc
	fsys   io.Closer // the driver's own, nil for a folder told from the project's watch
	once   sync.Once
}

// folder watches the folder at dir, until its end or ctx; nil when it cannot be watched, and the
// folder is then as it was read. Off the loop.
func (w *watcher) folder(ctx context.Context, dir string) *watch {
	rel, err := filepath.Rel(w.root, dir)
	if err != nil {
		return nil
	}
	if real, err := filepath.EvalSymlinks(dir); w.whole && err == nil && real == dir { // through a link it is elsewhere
		if s := w.share(ctx, filepath.ToSlash(rel)); s != nil {
			return s
		}
	}
	if s := drive(ctx, w.root, filepath.ToSlash(rel)); s != nil {
		return s
	}
	return drive(ctx, dir, ".") // a link out of the project, which a driver rooted there does not follow
}

// share is the folder rel told from the project's one watch, which is started with the first.
func (w *watcher) share(ctx context.Context, rel string) *watch {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.over {
		return nil
	}
	if w.one == nil {
		one := drive(ctx, w.root, ".", vfs.Recursive(), vfs.SkipDirs(func(dir string) bool { return path.Base(dir) == ".git" }))
		if one == nil {
			return nil
		}
		w.one = one
		go w.pass(one)
	}
	s := &watch{events: make(chan vfs.Event, 1)}
	s.cancel = func() { w.drop(s) }
	w.subs[s] = rel
	return s
}

// pass hands each event of the project's watch to the folder it is in, or, when events were lost, to
// every folder they may have been in. The watch over, so is every folder's. A file that was written is
// not handed on: wait passes over it, and waiting there it would take the place of one that matters.
func (w *watcher) pass(one *watch) {
	for e := range one.driver {
		if e.Op == vfs.OpWrite {
			continue
		}
		w.mu.Lock()
		for s, rel := range w.subs {
			lost := e.Op == vfs.OpOverflow && (e.Path == "" || e.Path == "." || rel == e.Path || strings.HasPrefix(rel, e.Path+"/"))
			if lost || e.Op != vfs.OpOverflow && path.Dir(e.Path) == rel {
				select {
				case s.events <- e:
				default: // one is waiting already: the folder is read again for both
				}
			}
		}
		w.mu.Unlock()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.one == one {
		w.one = nil
	}
	for s := range w.subs {
		delete(w.subs, s)
		close(s.events)
	}
	one.end()
}

// drop is the end of a folder told from the project's watch.
func (w *watcher) drop(s *watch) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.subs[s]; ok {
		delete(w.subs, s)
		close(s.events)
	}
}

// end is the end of the project: its watch and every folder told from it.
func (w *watcher) end() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.over = true
	w.one.end()
}

// drive watches the folder rel under root with a driver of its own, by a poll where the system has no
// watch; nil when neither can be.
func drive(ctx context.Context, root, rel string, opts ...vfs.WatchOption) *watch {
	fsys, err := local.New(root, local.RootPerOperation())
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	var events <-chan vfs.Event
	if w, ok := vfs.FS(fsys).(vfs.Watcher); ok { // not on every system
		events, err = w.Watch(ctx, rel, opts...)
	}
	if events == nil && len(opts) == 0 { // a whole project is not polled: each folder read is
		events, err = vfs.Poll(ctx, fsys, rel, poll)
	}
	if events == nil || err != nil {
		cancel()
		_ = fsys.Close()
		return nil
	}
	return &watch{driver: events, cancel: cancel, fsys: fsys}
}

// wait answers true once something came or went and the folder is quiet again, and false when the
// watch is over.
func (w *watch) wait() bool {
	events := w.driver
	if w.events != nil {
		events = w.events
	}
	var quiet <-chan time.Time
	for {
		select {
		case e, ok := <-events:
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
		if w.fsys == nil {
			return
		}
		go func() { // the driver is the watch's until its events end
			for range w.driver {
			}
			_ = w.fsys.Close()
		}()
	})
}
