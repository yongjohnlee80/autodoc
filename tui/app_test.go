package tui

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yongjohnlee80/golib/search"
	tuicore "github.com/yongjohnlee80/golib/tui"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
	"github.com/yongjohnlee80/golib/tui/decl/themes"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
	"github.com/yongjohnlee80/golib/vfs"
	"github.com/yongjohnlee80/golib/vfs/memfs"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/docs"
	"github.com/yongjohnlee80/autodoc/core/follow"
	"github.com/yongjohnlee80/autodoc/core/index"
	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/paths"
	"github.com/yongjohnlee80/autodoc/core/registrations"
	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/todo"
	"github.com/yongjohnlee80/autodoc/core/todo/todotest"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/autodoc/tui/system"
)

func md(p string) bool { return strings.HasSuffix(p, ".md") }

// committing is memfs whose conditional writes land, then report a failure after the commit point.
type committing struct{ *memfs.FS }

func (c committing) WriteFileIf(ctx context.Context, name string, r io.Reader, want vfs.Version, opts ...vfs.WriteOption) (vfs.FileInfo, error) {
	fi, err := c.FS.WriteFileIf(ctx, name, r, want, opts...)
	if err != nil {
		return fi, err
	}
	return vfs.FileInfo{}, &vfs.CommitError{Path: name, Info: fi, Err: errors.New("fsync: input/output error")}
}

// daemon is a real autodoc daemon for the TUI to talk to: the RPC server over the core, on a unix
// socket, with its workspaces on memfs so a test can change the files underneath.
type daemon struct {
	sock    string
	fs      map[string]*memfs.FS
	db      *store.Store
	stop    func()
	stopped chan struct{} // closed once its server has stopped, by stop or by sys.shutdown
	// the todo system, over an in-memory disk where each workspace's root is a folder
	todos    *todo.Manager
	todoDisk *todotest.Disk
}

// fakeRoot is the root folder of a test daemon's workspace whose files are in memory: absolute on
// this OS, so a path the TUI joins to it is one (/kb on Unix; on Windows kb at the temp folder's
// drive, C:\kb), and on no disk.
func fakeRoot(ws string) string {
	return filepath.Join(filepath.VolumeName(os.TempDir())+string(filepath.Separator), ws)
}

// startDaemon serves the workspaces named (each with its files, path then content). A name ending
// in "!" is served on a filesystem whose writes land and then fail (Committed).
func startDaemon(t *testing.T, workspaces map[string][]string) *daemon {
	t.Helper()
	return startDaemonOn(t, "", workspaces)
}

// startDaemonOn is startDaemon on the socket sock ("" for a new one).
func startDaemonOn(t *testing.T, sock string, workspaces map[string][]string) *daemon {
	t.Helper()
	return startDaemonWith(t, sock, workspaces, daemonOpts{})
}

// daemonOpts change the daemon: hold pauses its first scan part-way (one indexing worker, and the
// daemon serves without waiting for the scan); prefs are the preferences its
// store starts with, nil for the tests' own (the status line shown, which most tests read); emb
// serves embedding providers.
type daemonOpts struct {
	// events keeps the event log, so a window hears another's changes
	events bool
	hold   *scanHold
	prefs  map[string]string
	// newUser leaves the menu bar and the status line to their defaults (shown, v0.3.3); without it
	// the store hides the menu bar and the status line unless prefs names them, as the cells were
	// written against
	newUser bool
	emb     rpc.Embeddings
	version string // its hello's; "" is v-test
	// warming is each workspace's index.status warming reasons; nil is ready
	warming func() []string
	// notReady fails this many workspace lookups first (every verb on a workspace), as a daemon
	// still starting up can
	notReady int32
	// reg are the registrations its sys.capabilities reports
	// (docs/decisions/search.md#registered-chunkers-and-derivers); zero: the community build's
	reg registrations.Tables
	// deriver, when set, is its build's deriver: it indexes and reads PDFs with it, and reports it
	deriver registrations.Deriver
	// goChunker, when set, is its build's chunker for .go (or chunked), reported as deriver is
	goChunker search.Chunker
	// goFiles admits .go files (or chunked), whether or not it has a chunker for them
	goFiles bool
	// chunked is the extension goChunker reads and goFiles admits in place of .go: one no source
	// language claims, for a test of a file the community build reads as Markdown
	chunked string
	// roots, when one names a workspace, is that workspace's files as another daemon left them: the
	// same daemon after a restart. Its notes are not written again.
	roots map[string]*memfs.FS
	// storeAt, when set, is where the daemon's store is: the path a config names, so a client bound
	// to that config's store finds its daemon serving it (a real daemon's store_id). "" is a temp one.
	storeAt string
	// ids gives each workspace an id, as a real daemon's store does: an agent has a crew session only in one
	ids bool
	// gone, when set, is asked of each workspace: one it answers true for is served no more
	gone func(name string) bool
	// grants are in its store before it serves: the stand-in's (productgrants_test.go), by holder
	grants map[string][]string
	// crew, when set, is served too: the crew.* verbs, on its own store (tui/crew/crewbridges_test.go)
	crew *crew.Manager
	// modules are served too: a cell's own verbs (crewinboxview_tui_test.go)
	modules []module.Module
}

// testPrefs are the preferences a test's store starts with: the status line shown, since it says
// what the TUI did.
var testPrefs = map[string]string{"tui.status.shown": "true", "tui.toast.seconds": "1",
	// no About over the page and no look for a release: a test asks for them itself
	"tui.about.atstart": "false", "tui.update.check": "false"}

// scanHold pauses a daemon's scan part-way, on the test's word rather than a clock: the first after
// file reads go through, and every later one waits for release. A scan paced by a sleep per read
// was a race against the test's own steps, lost whenever the host was slow enough that the scan
// ended before the test looked (the race build on a loaded machine).
type scanHold struct {
	after int32
	reads atomic.Int32
	open  chan struct{}
	once  sync.Once
}

func newScanHold(after int32) *scanHold { return &scanHold{after: after, open: make(chan struct{})} }

// release lets the held reads, and every later one, through. Idempotent.
func (h *scanHold) release() { h.once.Do(func() { close(h.open) }) }

// heldFS is a workspace's FS whose reads past the hold's first wait for its release, or for ctx.
type heldFS struct {
	vfs.FS
	h *scanHold
}

func (f heldFS) Open(ctx context.Context, name string, offset int64) (io.ReadCloser, error) {
	if f.h.reads.Add(1) > f.h.after {
		select {
		case <-f.h.open:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.FS.Open(ctx, name, offset)
}

func startDaemonWith(t *testing.T, sock string, workspaces map[string][]string, o daemonOpts) *daemon {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	d := &daemon{fs: map[string]*memfs.FS{}}
	var served []rpc.Workspace
	var cores sync.WaitGroup // the indexers and followers, stopped before the store closes
	// one store for the daemon's workspaces; closed after the indexers stop (cleanups run last first)
	storePath := o.storeAt
	if storePath == "" {
		storePath = filepath.Join(t.TempDir(), "autodoc.db")
	}
	db, err := openDaemonStoreAt(t, storePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // its error said, so a store still held at its folder's removal says which way it went
		if err := db.Close(); err != nil {
			t.Errorf("the test daemon's store did not close: %v", err)
		}
	})
	for holder, caps := range o.grants {
		if _, err := db.SetGrants(context.Background(), standInName, holder, caps, true); err != nil {
			t.Fatal(err)
		}
	}
	// a daemon says the store it serves (store_id), as a real one does: a client bound to a config's
	// store refuses one from protocol 13 on that says none (endpoint.CheckStore)
	storeID, err := store.Identity(storePath)
	if err != nil {
		t.Fatal(err)
	}
	d.db = db
	var derives *registrations.Table
	var docOpts []docs.Option
	chunked := cmp.Or(o.chunked, ".go")
	if o.deriver != nil || o.goChunker != nil {
		var chunkers map[string]search.Chunker
		if o.goChunker != nil {
			chunkers = map[string]search.Chunker{chunked: o.goChunker}
		}
		if derives, err = registrations.New(chunkers, o.deriver); err != nil {
			t.Fatal(err)
		}
		docOpts = []docs.Option{docs.WithRegistrations(derives.Kinds()), docs.WithDeriver(derives)}
		o.reg = derives.Tables()
	}
	match := func(p string) bool {
		return md(p) || o.deriver != nil && strings.HasSuffix(p, ".pdf") || (o.goFiles || o.goChunker != nil) && strings.HasSuffix(p, chunked)
	}
	prefs := o.prefs
	if prefs == nil {
		prefs = testPrefs
	}
	// a test's own preferences start quiet too, unless it names these itself
	prefs = maps.Clone(prefs)
	for _, k := range []string{system.PrefAboutAt, system.PrefUpdates} {
		if _, set := prefs[k]; !set {
			prefs[k] = "false"
		}
	}
	switch {
	case o.newUser && o.prefs == nil:
		delete(prefs, prefStatus) // testPrefs' own: a new user's store holds neither
		delete(prefs, prefMenuHide)
	case !o.newUser:
		for k, v := range map[string]string{prefMenuHide: "true", prefStatus: "false"} {
			if _, set := prefs[k]; !set {
				prefs[k] = v
			}
		}
	}
	for k, v := range prefs {
		if err := db.SetPreference(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range sortedKeys(workspaces) {
		wsName := strings.TrimSuffix(name, "!")
		mem, kept := o.roots[wsName]
		if !kept {
			mem = memfs.New()
		}
		var fsys vfs.FS = mem
		if wsName != name {
			fsys = committing{mem}
		}
		// the indexer's reads alone are held: the documents a client opens (docs) go through, or a
		// read of one could take the hold's free reads and leave the scan with nothing pending
		ixfs, workers := fsys, 0
		if o.hold != nil {
			ixfs, workers = heldFS{fsys, o.hold}, 1
			t.Cleanup(o.hold.release) // a daemon stopping never waits on a held read
		}
		d.fs[wsName] = mem
		notes := workspaces[name]
		for i := 0; i < len(notes) && !kept; i += 2 {
			if dir := path.Dir(notes[i]); dir != "." { // a workspace's own path: slashes on every OS
				_ = mem.MkdirAll(ctx, dir)
			}
			if _, err := mem.WriteFile(ctx, notes[i], strings.NewReader(notes[i+1])); err != nil {
				t.Fatal(err)
			}
		}
		row, err := db.AddWorkspace(ctx, wsName, fakeRoot(wsName), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		ixs := index.NewStore(db, row.ID)
		ix := index.New(ixs, ixfs, index.WithMatch(match), index.WithBatching(0, 5*time.Millisecond), index.WithWorkers(workers), index.WithRegistrations(derives))
		f := follow.New(fsys, ix, ix, follow.WithMatch(match), follow.WithPollInterval(20*time.Millisecond))
		ix.SetRescanner(f)
		cores.Go(func() { _ = ix.Run(ctx) })
		cores.Go(func() { _ = f.Run(ctx) })
		served = append(served, rpc.Static(rpc.WorkspaceInfo{Name: wsName, Root: fakeRoot(wsName), Include: []string{"**/*.md"}, Index: ix, Docs: docs.New(fsys, match, docOpts...), Following: f.Status, Warming: o.warming}))
		// wait until the files are indexed, so the first listing has them (a held daemon does not)
		for deadline := time.Now().Add(indexWait); o.hold == nil; time.Sleep(10 * time.Millisecond) {
			st, _ := ixs.Status(ctx)
			if st.Docs == int64(len(notes)/2) && st.PendingJobs == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("workspace %s did not index", wsName)
			}
		}
	}
	d.sock = sock
	if sock == "" {
		dir, err := os.MkdirTemp("", "adt")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		d.sock = ipc.ScratchAddr(dir, "s.sock")
	}
	ln, err := ipc.Listen(d.sock, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	opts := []rpc.Option{rpc.WithListener(ln), rpc.WithStoreID(storeID), rpc.WithPreferences(db), rpc.WithRegistrations(o.reg), rpc.WithDisks(diskVolumes(t, docOpts...))}
	if o.emb != nil {
		opts = append(opts, rpc.WithEmbeddings(o.emb))
	}
	if o.events {
		opts = append(opts, rpc.WithEvents(db))
	}
	version := o.version
	if version == "" {
		version = "v-test"
	}
	if o.ids {
		for i, w := range served {
			served[i] = numbered{w, int64(i + 1)}
		}
	}
	var set rpc.Workspaces = rpc.Fixed(served...)
	if o.notReady > 0 {
		nr := &notReadyWorkspaces{Workspaces: set}
		nr.left.Store(o.notReady)
		set = nr
	}
	if o.gone != nil {
		set = goneWorkspaces{set, o.gone}
	}
	d.todoDisk = todotest.NewDisk()
	roots := todotest.Roots{}
	for _, w := range served { // the store's root as core/todo opens it: the slash form, its volume kept
		roots[w.Name()] = paths.Slash(w.Root())
		d.todoDisk.MkdirAll(paths.Slash(w.Root()))
	}
	d.todos = todo.New(roots, d.todoDisk, todotest.NewJournal())
	opts = append(opts, rpc.WithModules(d.todos))
	if o.crew != nil {
		opts = append(opts, rpc.WithModules(o.crew))
	}
	opts = append(opts, rpc.WithModules(o.modules...))
	srv := rpc.New(set, version, opts...)
	done := make(chan struct{})
	d.stopped = done
	// the server's own result is said, not dropped: a shutdown that returns nil has drained every
	// request it took (golib's Run), and one that timed out draining names what it gave up on
	var runErr error
	go func() { runErr = srv.Run(ctx); close(done) }()
	said := false // a cell's own stop and its cleanup's both come here: the result is said once
	stopped := func() {
		cancel()
		<-done
		// said before any other wait, which could hang and bury it
		if serverFailed(runErr) && !said {
			said = true
			t.Errorf("the test daemon's server did not shut down cleanly: %v", runErr)
		}
		cores.Wait()
	}
	d.stop = stopped
	t.Cleanup(stopped) // before the store closes (its cleanup runs after)
	return d
}

// serverFailed is whether a test daemon's server.Run result is a failure: anything but nil or
// nothing but cancellation (a stop before it listened). A joined error is a failure when any part of
// it is, and a wrapped one when what it wraps is: a drain that timed out, joined with a
// cancellation, is still said, however it is wrapped.
func serverFailed(err error) bool {
	switch e := err.(type) {
	case nil:
		return false
	case interface{ Unwrap() []error }:
		for _, part := range e.Unwrap() {
			if serverFailed(part) {
				return true
			}
		}
		return false
	case interface{ Unwrap() error }:
		if inner := e.Unwrap(); inner != nil {
			return serverFailed(inner)
		}
	}
	return !errors.Is(err, context.Canceled)
}

// TestATestDaemonsServerFailureIsSaid: a cancellation alone is a clean stop; a drain failure is a
// failure, joined with a cancellation or not.
func TestATestDaemonsServerFailureIsSaid(t *testing.T) {
	t.Parallel()
	drain := errors.New("drain: timed out with a request still running")
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"cancelled", context.Canceled, false},
		{"cancelled, wrapped", fmt.Errorf("listen: %w", context.Canceled), false},
		{"cancelled twice, joined", errors.Join(context.Canceled, context.Canceled), false},
		{"a drain failure", drain, true},
		{"a drain failure joined with a cancellation", errors.Join(context.Canceled, drain), true},
		{"nested", errors.Join(context.Canceled, errors.Join(nil, drain)), true},
		{"a joined drain failure, wrapped", fmt.Errorf("shutdown: %w", errors.Join(context.Canceled, drain)), true},
		{"a joined cancellation, wrapped", fmt.Errorf("shutdown: %w", errors.Join(context.Canceled, context.Canceled)), false},
		{"a wrapped joined drain failure, joined again", errors.Join(fmt.Errorf("serve: %w", errors.Join(context.Canceled, drain)), context.Canceled), true},
	} {
		if got := serverFailed(c.err); got != c.want {
			t.Errorf("%s: serverFailed(%v) = %v, want %v", c.name, c.err, got, c.want)
		}
	}
}

func sortedKeys(m map[string][]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func (d *daemon) read(t *testing.T, ws, p string) string {
	t.Helper()
	r, err := d.fs[ws].Open(context.Background(), p, 0)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func (d *daemon) write(t *testing.T, ws, p, s string) {
	t.Helper()
	if _, err := d.fs[ws].WriteFile(context.Background(), p, strings.NewReader(s)); err != nil {
		t.Fatal(err)
	}
}

// running is the TUI under test: its host and its screen.
type running struct {
	h *Host
	s *decltest.Screen
}

func runTUI(t *testing.T, sess *Session, opt Options) *running {
	t.Helper()
	if opt.seams == nil {
		opt.seams = seamsFor(t) // the test's own, if it tuned any (seams_test.go)
	}
	h := newHost(sess, opt)
	s := decltest.RunWith(t, 100, 30, h.attach, h.options(opt)...)
	t.Cleanup(h.cancel)
	return &running{h: h, s: s}
}

// attached runs the TUI on d's socket, and waits for the workspace's files to be listed.
func attached(t *testing.T, d *daemon) *running {
	t.Helper()
	r := runTUI(t, NewSession(d.sock, nil), Options{})
	r.connected(t)
	r.waitWithin(t, "the notes listed", daemonWait, func() bool { return len(r.listed()) > 0 })
	return r
}

// connected waits for the TUI to connect and for the store's preferences to be in (loadPrefs). Until
// then it runs on the built-in defaults, the menu bar and the status line shown (v0.3.3), so a key
// pressed in between can open a menu on a bar the store's preferences then hide.
func (r *running) connected(t *testing.T) {
	t.Helper()
	r.waitConnected(t)
	r.prefsIn(t)
}

// waitConnected waits for the connection's toast: a dial and the hello, the daemon's work, so on
// daemonWait, never a frame's clock (decltest's WaitTimeout), which a loaded machine under -race
// outruns.
func (r *running) waitConnected(t *testing.T) {
	t.Helper()
	r.waitWithin(t, "the connection's toast", daemonWait, func() bool { return strings.Contains(r.s.String(), "connected — autodoc v-test") })
}

// waitAttached waits for the status line to name workspace ws: the connection and its listing, the
// daemon's work, so on daemonWait (waitConnected).
func (r *running) waitAttached(t *testing.T, ws string) {
	t.Helper()
	r.waitWithin(t, "the status line's · "+ws, daemonWait, func() bool { return strings.Contains(r.s.String(), "· "+ws) })
}

// prefsIn waits for the store's preferences to be read and applied (loadPrefs). A cell that sets
// h.prefs itself must wait for them first, or the store's answer, arriving later, replaces its
// setting.
func (r *running) prefsIn(t *testing.T) {
	t.Helper()
	r.waitWithin(t, "the store's preferences in", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.luaPrefsRead }) })
}

// listed is the workspace's files, as the pickers filter them.
func (r *running) listed() []string {
	return onLoop(r, func() []string { return append([]string(nil), r.h.files.Paths...) })
}

// waitListed waits for the workspace's files to be the n listed.
func (r *running) waitListed(t *testing.T, n int) {
	t.Helper()
	r.waitWithin(t, fmt.Sprintf("%d notes listed", n), daemonWait, func() bool { return len(r.listed()) == n })
}

// leader is SPC then k, from the page in Normal mode.
func (r *running) leader(t *testing.T, k rune) {
	t.Helper()
	r.keys(t, key(' '))
	r.s.WaitForText(t, "SPC — commands")
	r.keys(t, key(k))
	r.s.WaitFor(t, "the card closed", func(sc string) bool { return !strings.Contains(sc, "SPC — commands") })
}

func (r *running) keys(t *testing.T, evs ...tuicore.Event) { t.Helper(); r.s.Keys(t, evs...) }

func esc() tuicore.Event   { return tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: tuicore.KeyEscape} }
func enter() tuicore.Event { return tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: tuicore.KeyEnter} }
func key(r rune) tuicore.Event {
	return decltest.Rune(r)
}

func TestQClosesNavigationPanelsAndCards(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"note.md", "# Note\n"}})
	r := attached(t, d)
	for _, panel := range []struct {
		key   rune
		title string
	}{{'e', "┌ explorer"}, {'l', "links"}} {
		r.leader(t, panel.key)
		r.s.WaitForText(t, panel.title)
		r.keys(t, key('q'))
		r.s.WaitFor(t, "q closed "+panel.title, func(sc string) bool { return !strings.Contains(sc, panel.title) })
	}
	for _, card := range []struct {
		key   rune
		title string
	}{{0, "1 of"}, {'p', "SPC p — plugins"}} {
		if card.key == 0 { // the tutorial, which no key opens: Help › Tutorial… runs its entry
			if err := onLoop(r, func() error { return r.h.cat.Run("help.tutorial", nil) }); err != nil {
				t.Fatal(err)
			}
		} else {
			r.leader(t, card.key)
		}
		r.s.WaitForText(t, card.title)
		r.keys(t, key('q'))
		r.s.WaitFor(t, "q closed "+card.title, func(sc string) bool { return !strings.Contains(sc, card.title) })
	}
	r.keys(t, key(' '))
	r.s.WaitForText(t, "SPC — commands")
	r.keys(t, key('q'))
	r.s.WaitFor(t, "q closed the leader", func(sc string) bool { return !strings.Contains(sc, "SPC — commands") })
	r.leader(t, 'e')
	r.s.WaitForText(t, "┌ explorer")
	r.leader(t, 'L')
	r.s.WaitForText(t, "Enter keeps")
	r.keys(t, key('q'))
	r.s.WaitFor(t, "q cancelled arrangement", func(sc string) bool { return !strings.Contains(sc, "Enter keeps") })
}

func TestQTypesInAFocusedDialogField(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"note.md", "# Note\n"}})
	r := attached(t, d)
	onLoop(r, func() bool { r.h.open("pluginAdd"); return true })
	r.s.WaitForText(t, "add a plugin")
	r.keys(t, key('q'))
	r.s.WaitForText(t, "add a plugin")
	r.s.WaitForText(t, "q")
	r.keys(t, esc())
	r.s.WaitFor(t, "Escape closed the form", func(sc string) bool { return !strings.Contains(sc, "add a plugin") })
}

// typeInEditor types text in Insert mode and goes back to Normal.
func (r *running) typeInEditor(t *testing.T, text string) {
	t.Helper()
	r.keys(t, decltest.Alt('2'), key('i'))
	r.keys(t, decltest.Type(text)...)
	r.keys(t, esc())
}

// waitTyped waits for typeInEditor to be done: the buffer shown modified, and the editor back in
// Normal mode. Keys and a post are not ordered: a post right after the typing can run before its
// Esc, which then lands on whatever the post opened (a question's Esc is Stay).
func (r *running) waitTyped(t *testing.T) {
	t.Helper()
	r.s.WaitFor(t, "the typing done", func(string) bool {
		return onLoop(r, func() bool { return r.h.file.dirty && r.h.core.Mode() == editor.ModeNormal })
	})
}

// openByPicker opens a file through File › Open.
func (r *running) openByPicker(t *testing.T, p string) {
	t.Helper()
	// the picker filters the workspace's listing, the daemon's work: on daemonWait, not a frame's clock
	r.waitWithin(t, "the notes listed", daemonWait, func() bool { return len(r.listed()) > 0 })
	r.leader(t, 'o')
	r.s.WaitForText(t, "open a document")
	r.keys(t, decltest.Type(p)...)
	r.s.WaitFor(t, "the filter applied", func(sc string) bool { return strings.Contains(sc, "1 of ") })
	r.keys(t, tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: tuicore.KeyTab}, enter())
}

// onLoop reads the host's state where it lives: on the UI loop.
func onLoop[T any](r *running, read func() T) T {
	ch := make(chan T, 1)
	r.h.p.Post(func() { ch <- read() })
	return <-ch
}

func (r *running) file() openedFile   { return onLoop(r, func() openedFile { return *r.h.file }) }
func (r *running) editorText() string { return onLoop(r, r.h.core.Value) }

func (r *running) waitFile(t *testing.T, p string) {
	t.Helper()
	// the open is a read through the daemon, a round trip: on daemonWait, as waitOpened, not a frame's
	// clock (a loaded runner under -race still showed "opening page.md…" at WaitTimeout)
	r.waitWithin(t, "note "+p+" open", daemonWait, func() bool { n := r.file(); return n.open && n.path == p && !n.dirty })
	r.waitStatus(t, "opened "+p)
}

// waitStatus waits for the status line to hold text, read whole from App.status: the screen
// elides a long one at its width (a path under Windows' temporary folder is longer than one line).
func (r *running) waitStatus(t *testing.T, text string) {
	t.Helper()
	r.s.WaitFor(t, "the status "+text, func(string) bool { return r.statusHolds(text) })
}

// waitSaveStatus waits, as waitSave, for the status line to hold text (waitStatus's reading).
func (r *running) waitSaveStatus(t *testing.T, text string) {
	t.Helper()
	r.waitSave(t, "the status "+text, func() bool { return r.statusHolds(text) })
}

// statusHolds reports whether the status line, read whole from App.status, holds text.
func (r *running) statusHolds(text string) bool {
	return strings.Contains(onLoop(r, func() string { v, _ := r.h.p.Tree().Source("App.status"); return v.Raw }), text)
}

func TestEveryQMLFileIsSound(t *testing.T) {
	t.Parallel()
	decltest.Check(t, newHost(NewSession("unused", nil), Options{}).options(Options{})...)
}

// TestSearchesOpensEditsSaves: the search picker finds as the words are typed, its hits on the
// left and the file under the cursor on the right; Enter opens the hit in the editor, the cursor
// at its section; typed text marks it unsaved; Ctrl+S writes it to the file.
func TestSearchesOpensEditsSaves(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "# A\n\nintro\n\n## Birds\n\nkestrel notes\n", "b/c.md", "# C\n\nplover\n"}})
	r := attached(t, d)
	r.waitListed(t, 2)
	r.keys(t, decltest.Ctrl('g'))
	r.s.WaitForText(t, "words; a * ends a prefix")
	r.s.WaitForText(t, "search · lexical search") // no provider: its title says the search is by words
	r.keys(t, decltest.Type("kestrel")...)        // no Enter: the search runs as it is typed
	r.s.WaitFor(t, "the hit, previewed", func(sc string) bool {
		return strings.Contains(sc, "hits (1)") && strings.Contains(sc, "semantic off") && strings.Contains(sc, "kestrel notes") &&
			!strings.Contains(sc, "b/c.md")
	})
	// its relevance on the left of its row: first in the one retriever run
	if !regexp.MustCompile(`100% +a\.md`).MatchString(r.s.String()) {
		t.Errorf("the hit's relevance is not on its left:\n%s", r.s)
	}
	r.keys(t, enter())
	r.waitFile(t, "a.md")
	// the hit is the Birds section's text: the cursor opens on it, not on the file's first line
	if line := onLoop(r, func() string { l, _ := r.h.core.Line(); return r.h.core.Lines()[l] }); line != "kestrel notes" {
		t.Errorf("the cursor opened on %q, not on the hit", line)
	}
	r.typeInEditor(t, "EDITED ")
	r.s.WaitFor(t, "unsaved mark", func(sc string) bool { return strings.Contains(sc, "a.md [+]") })
	r.keys(t, decltest.Ctrl('s'))
	r.waitSaveAnswer(t, "saved a.md")
	if got := d.read(t, "kb", "a.md"); !strings.Contains(got, "EDITED ") || !strings.Contains(got, "kestrel notes") {
		t.Errorf("the file after the save: %q", got)
	}
	r.s.WaitFor(t, "the mark gone", func(sc string) bool { return !strings.Contains(sc, "[+]") })
}

// TestThePickerKeepsTheFileName: a path too long for the open picker's list loses its start, not
// its file name.
func TestThePickerKeepsTheFileName(t *testing.T) {
	t.Parallel()
	deep := "archive/2026/09/projects/autodoc/reviews/2026-09-29-the-review-of-the-store.md"
	d := startDaemon(t, map[string][]string{"kb": {deep, "# R\n\nreview\n"}})
	r := attached(t, d)
	r.leader(t, 'o')
	r.s.WaitFor(t, "the note's file name", func(sc string) bool {
		return strings.Contains(sc, "files (1 of 1)") && strings.Contains(sc, "the-store.md")
	})
	// the list's row: the one holding the file name and not the preview's title
	for _, line := range strings.Split(r.s.String(), "\n") {
		if strings.Contains(line, "the-store.md") && strings.Contains(line, "archive/2026") && !strings.Contains(line, "┌") {
			t.Fatalf("the list kept the path's start and not its end:\n%s", r.s)
		}
	}
}

// TestAConflictAsks: a file changed on disk since it was opened is not overwritten: the save asks,
// and keep, reload and overwrite each do what they say.
func TestAConflictAsks(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "one\n"}})
	r := attached(t, d)
	r.openByPicker(t, "a.md")
	r.waitFile(t, "a.md")
	conflict := func() {
		t.Helper()
		r.keys(t, decltest.Ctrl('s'))
		r.waitSaveAnswer(t, "file changed on disk")
	}
	// keep: the edits stay, unsaved, and the disk is untouched
	d.write(t, "kb", "a.md", "theirs\n")
	r.typeInEditor(t, "mine ")
	conflict()
	r.keys(t, key('k'))
	r.s.WaitForText(t, "kept your changes")
	if got := d.read(t, "kb", "a.md"); got != "theirs\n" || !r.file().dirty {
		t.Fatalf("after keep: disk %q, dirty %v", got, r.file().dirty)
	}
	// overwrite: the disk gets mine
	conflict()
	r.keys(t, key('o'))
	r.waitSaveAnswer(t, "saved a.md")
	if got := d.read(t, "kb", "a.md"); got != "mine one\n" {
		t.Fatalf("after overwrite: disk %q", got)
	}
	// reload: the editor gets the disk's, clean, and mine is one u away
	d.write(t, "kb", "a.md", "theirs again\n")
	r.typeInEditor(t, "lost ")
	conflict()
	r.keys(t, key('r'))
	r.s.WaitForText(t, "reloaded a.md from disk")
	if got := r.editorText(); got != "theirs again\n" || r.file().dirty {
		t.Errorf("after reload: editor %q, dirty %v", got, r.file().dirty)
	}
	r.undo()
	r.s.WaitFor(t, "mine back", func(string) bool { return strings.Contains(r.editorText(), "lost ") })
}

// TestUnsavedWorkIsNeverLostQuietly: opening another file asks nothing, and the buffer left keeps
// its unsaved changes; closing a modified buffer asks: stay keeps it, save writes it first, discard
// drops it.
func TestUnsavedWorkIsNeverLostQuietly(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "aaa\n", "b.md", "bbb\n"}})
	r := attached(t, d)
	r.openByPicker(t, "a.md")
	r.waitFile(t, "a.md")
	r.typeInEditor(t, "X")
	r.openByPicker(t, "b.md")
	r.waitFile(t, "b.md")
	if strings.Contains(r.s.String(), "unsaved file") {
		t.Fatal("opening another file asked about a.md's unsaved changes")
	}
	r.openByPicker(t, "a.md") // its buffer, shown again: the edit is there
	r.waitBuffer(t, "a.md")
	if !strings.Contains(r.editorText(), "Xaaa") || !r.file().dirty {
		t.Fatalf("a.md shown again: %q, dirty %v", r.editorText(), r.file().dirty)
	}
	closeShown := func() {
		t.Helper()
		r.waitTyped(t)
		onLoop(r, func() bool { r.h.closeShownBuffer(); return true })
		r.s.WaitForText(t, "unsaved file")
	}
	closeShown()
	r.keys(t, key('t'))
	r.s.WaitFor(t, "still a.md, unsaved", func(sc string) bool { return strings.Contains(sc, "a.md [+]") && !strings.Contains(sc, "unsaved file") })
	closeShown()
	r.keys(t, key('s'))
	r.waitSave(t, "b.md shown", func() bool { n := r.file(); return n.open && n.path == "b.md" }) // a.md written and closed: b.md, open already, is shown
	if got := d.read(t, "kb", "a.md"); got != "Xaaa\n" {
		t.Errorf("save, then close: a.md %q", got)
	}
	r.typeInEditor(t, "Y")
	closeShown()
	r.keys(t, key('d'))
	r.s.WaitFor(t, "b.md closed", func(string) bool {
		return onLoop(r, func() bool { return r.h.bufferOf(feature.FileRef{WS: "kb", Path: "b.md"}) == nil })
	})
	if got := d.read(t, "kb", "b.md"); got != "bbb\n" {
		t.Errorf("discard wrote b.md: %q", got)
	}
}

// TestQuitOverUnsavedAsks: quitting with unsaved changes asks; with none it quits at once.
func TestQuitOverUnsavedAsks(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "aaa\n"}})
	r := attached(t, d)
	r.openByPicker(t, "a.md")
	r.waitFile(t, "a.md")
	r.typeInEditor(t, "X")
	r.keys(t, decltest.Ctrl('q'))
	r.s.WaitForText(t, "Save them before you quit?")
	r.keys(t, key('t')) // Stay
	r.s.WaitFor(t, "stayed", func(sc string) bool { return !strings.Contains(sc, "before you quit?") })
	r.keys(t, decltest.Ctrl('q'))
	r.s.WaitForText(t, "Save them before you quit?")
	r.keys(t, key('d')) // Discard
	select {
	case <-r.s.Quit():
	case <-time.After(3 * time.Second):
		t.Fatal("did not quit")
	}
}

// TestQuitOverUnsavedCanSaveFirst: Save in the quit question writes the file, then quits.
func TestQuitOverUnsavedCanSaveFirst(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "aaa\n"}})
	r := attached(t, d)
	r.openByPicker(t, "a.md")
	r.waitFile(t, "a.md")
	r.typeInEditor(t, "X")
	r.keys(t, decltest.Ctrl('q'))
	r.s.WaitForText(t, "Save them before you quit?")
	r.keys(t, key('s'))
	select {
	case <-r.s.Quit():
	case <-time.After(daemonWait): // the save is the daemon's work (waitSave)
		t.Fatal("did not quit after the save")
	}
	if got := d.read(t, "kb", "a.md"); got != "Xaaa\n" {
		t.Fatalf("on disk: %q", got)
	}
}

// TestCommittedIsReadBack: a save the daemon reports as landed-then-failed is read back, and adopted
// when the disk holds what was written.
func TestCommittedIsReadBack(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb!": {"a.md", "one\n"}})
	r := attached(t, d)
	r.openByPicker(t, "a.md")
	r.waitFile(t, "a.md")
	r.typeInEditor(t, "two ")
	r.keys(t, decltest.Ctrl('s'))
	r.waitSaveAnswer(t, "saved a.md")
	if r.file().dirty || d.read(t, "kb", "a.md") != "two one\n" {
		t.Fatalf("dirty %v, disk %q", r.file().dirty, d.read(t, "kb", "a.md"))
	}
	// the adopted version is the disk's: the next save is not a conflict
	r.typeInEditor(t, "three ")
	r.keys(t, decltest.Ctrl('s'))
	r.waitSave(t, "the second save", func() bool { return strings.Contains(d.read(t, "kb", "a.md"), "three") })
	if strings.Contains(r.s.String(), "file changed on disk") {
		t.Error("the adopted version conflicted")
	}
}

// TestBacklinks: SPC l opens the explorer's drawer on its Links tab, over the files linking to the
// open one, the cursor on the first, and Enter opens it, hiding the drawer
// (docs/decisions/editor.md#dock-clicks-hide-and-show); SPC l shows it again, and it holds src.md's
// own links.
func TestBacklinks(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"target.md", "# Target\n", "src.md", "see [[target]]\n"}})
	r := attached(t, d)
	r.openByPicker(t, "target.md")
	r.waitFile(t, "target.md")
	r.leader(t, 'l')
	r.s.WaitFor(t, "the backlink", func(sc string) bool { return strings.Contains(sc, "backlinks (1)") && strings.Contains(sc, "src.md") })
	r.keys(t, enter())
	r.waitFile(t, "src.md")
	r.s.WaitFor(t, "the drawer hidden, the editor's keyboard", func(string) bool { return r.hidden("explorer") && r.focusedOn("editor") })
	r.leader(t, 'l')
	r.s.WaitForText(t, "links (1) · d depth") // src.md's own: its link to target.md
	r.s.WaitForText(t, "  target.md")
}

// TestWorkspaces: the picker lists the daemon's workspaces, and switching lists the other's files.
func TestWorkspaces(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"alpha": {"a.md", "a\n"}, "beta": {"b1.md", "b\n", "b2.md", "b\n"}})
	sess := NewSession(d.sock, nil)
	release := make(chan struct{})
	sess.SetBeforeCall(func(method string, params []any) {
		if method == "index.list" && len(params) > 0 && params[0] == "beta" {
			<-release
		}
	})
	r := runTUI(t, sess, Options{})
	r.waitAttached(t, "alpha")
	r.waitListed(t, 1)
	r.keys(t, decltest.Ctrl('w'))
	r.s.WaitForText(t, "beta")
	r.keys(t, key('j'), enter())
	r.waitAttached(t, "beta")
	// beta's files not come yet: the pickers have none, not alpha's
	if got := r.listed(); len(got) != 0 {
		t.Fatalf("in beta, before its notes came, the pickers had %v", got)
	}
	close(release)
	r.waitListed(t, 2)
	if got := r.listed(); got[1] != "b2.md" {
		t.Errorf("beta's notes: %v", got)
	}
}

// TestConnectFailedSaysSo: with nothing on the socket and no daemon to start, the TUI says so.
func TestConnectFailedSaysSo(t *testing.T) {
	t.Parallel()
	sess := NewSession(ipc.ScratchAddr(t.TempDir(), "none.sock"), nil)
	sess.SetProbeWindow(200 * time.Millisecond)
	r := runTUI(t, sess, Options{})
	r.s.WaitFor(t, "the failure", func(sc string) bool {
		return strings.Contains(sc, "connect failed") && strings.Contains(sc, "[disconnected]")
	})
}

// TestSpawnsTheDaemonOnce: nothing answering, the TUI starts the daemon once, and attaches.
func TestSpawnsTheDaemonOnce(t *testing.T) {
	if ipc.Network != "unix" {
		t.Skip("the fake spawn links a socket's path to a running daemon: a named pipe has no path to link")
	}
	t.Parallel()
	dir, err := os.MkdirTemp("", "ads")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := ipc.ScratchAddr(dir, "s.sock")
	// the daemon "spawned" is one already running elsewhere: spawning links the socket path to it,
	// after a while (as a real daemon takes time to come up), so the dial retries in between
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	var spawns atomic.Int32
	sess := NewSession(sock, func() (string, error) {
		spawns.Add(1)
		target := d.sock
		time.AfterFunc(300*time.Millisecond, func() { _ = os.Symlink(target, sock) })
		return "/state/serve.log", nil
	})
	r := runTUI(t, sess, Options{})
	r.connected(t)
	r.waitListed(t, 1)
	if n := spawns.Load(); n != 1 {
		t.Errorf("spawned %d times", n)
	}
}

// TestEveryThemeKeepsTextLegible: under each shipped theme the status line, the explorer and the
// note wear a foreground that differs from their background.
func TestEveryThemeKeepsTextLegible(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "legible text\n"}})
	for _, name := range themes.Names() {
		t.Run(name, func(t *testing.T) {
			src := themeImport.ReplaceAll(layout, []byte("import autodoc.theme."+name+" 1.0"))
			r := runTUI(t, NewSession(d.sock, nil), Options{Layout: src})
			r.connected(t)
			r.waitListed(t, 1) // the picker filters the files listed: listed first
			r.openByPicker(t, "a.md")
			r.waitFile(t, "a.md")
			legible := func(text string) {
				t.Helper()
				x, y, ok := find(r.s.Backend.Snapshot(), text)
				if !ok {
					t.Fatalf("%q is not on screen:\n%s", text, r.s.String())
				}
				// the terminal's own foreground on its own background is legible (mono's documents);
				// any other pair must differ
				c := r.s.Backend.Snapshot()[y][x]
				terminals := c.Attrs.FG.Kind == tuicore.CellColorDefault && c.Attrs.BG.Kind == tuicore.CellColorDefault
				if !terminals && c.Attrs.FG == c.Attrs.BG && c.Attrs.Mask&tuicore.AttrReverse == 0 {
					t.Errorf("%q: foreground equals background (%+v)", text, c.Attrs)
				}
			}
			r.s.WaitForText(t, "legible text") // a note's page is drawn once its export is back (notepage.go)
			legible("legible text")
			legible("opened a.md")
			// the explorer, over the page's left
			r.leader(t, 'e')
			r.s.WaitForText(t, "explorer")
			legible("explorer")
			legible("kb")
		})
	}
}

// find is where text starts on a snapshot.
func find(cells [][]tuicore.Cell, text string) (int, int, bool) {
	for y, row := range cells {
		var b bytes.Buffer
		var xs []int
		for x, c := range row {
			if c.Content == "" {
				continue
			}
			for range len(c.Content) {
				xs = append(xs, x)
			}
			b.WriteString(c.Content)
		}
		if i := strings.Index(b.String(), text); i >= 0 {
			return xs[i], y, true
		}
	}
	return 0, 0, false
}

// TestASlowOpenNeverReplacesALaterOne: an open whose answer comes after a later open's is dropped:
// the editor holds the file opened last.
func TestASlowOpenNeverReplacesALaterOne(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"slow.md", "slow text\n", "fast.md", "fast text\n"}})
	sess := NewSession(d.sock, nil)
	release := make(chan struct{})
	sess.SetBeforeCall(func(method string, params []any) {
		if method == "doc.read" && len(params) > 1 && params[1] == "slow.md" {
			<-release
		}
	})
	r := runTUI(t, sess, Options{})
	r.waitListed(t, 2)
	r.h.p.Post(func() { r.h.openPath("slow.md") })
	r.s.WaitForText(t, "opening slow.md")
	r.h.p.Post(func() { r.h.openPath("fast.md") })
	r.waitFile(t, "fast.md")
	close(release) // the slow answer lands now, after the later open
	time.Sleep(100 * time.Millisecond)
	if n, text := r.file(), r.editorText(); n.path != "fast.md" || text != "fast text\n" {
		t.Errorf("after the slow answer: %s holding %q", n.path, text)
	}
}

// TestCommittedThenOverwrittenIsAConflict: a save that landed, then failed a follow-up, and was
// overwritten by someone else before the read-back, is a conflict: the other writer's version is
// not adopted as the one the editor holds.
func TestCommittedThenOverwrittenIsAConflict(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb!": {"a.md", "one\n"}})
	sess := NewSession(d.sock, nil)
	wrote := false
	sess.SetBeforeCall(func(method string, params []any) {
		if method == "doc.write" {
			wrote = true
		} else if method == "doc.read" && wrote {
			wrote = false
			d.write(t, "kb", "a.md", "someone else\n") // between the write and its read-back
		}
	})
	r := runTUI(t, sess, Options{})
	r.waitListed(t, 1)
	r.openByPicker(t, "a.md")
	r.waitFile(t, "a.md")
	r.typeInEditor(t, "mine ")
	r.keys(t, decltest.Ctrl('s'))
	r.waitSaveAnswer(t, "file changed on disk")
	if !r.file().dirty {
		t.Error("the note reads as saved")
	}
}

// TestReconnects: when the daemon goes, the TUI says so and connects again to the next one on the
// socket, listing its files.
func TestReconnects(t *testing.T) {
	t.Parallel()
	d1 := startDaemonOn(t, "", map[string][]string{"kb": {"a.md", "a\n"}})
	r := runTUI(t, NewSession(d1.sock, nil), Options{})
	r.waitListed(t, 1)
	d1.stop()
	r.s.WaitFor(t, "the disconnect", func(sc string) bool {
		return strings.Contains(sc, "reconnecting") || strings.Contains(sc, "connecting to")
	})
	startDaemonOn(t, d1.sock, map[string][]string{"kb": {"a.md", "a\n", "b.md", "b\n"}})
	r.waitWithin(t, "the reconnection's toast", daemonWait, func() bool { return strings.Contains(r.s.String(), "connected — autodoc") })
	r.waitListed(t, 2)
}

// TestASaveNeverDropsANewerEdit: an edit made while a guarded save is on its way is not dropped by
// what the save guarded: the close asks again.
func TestASaveNeverDropsANewerEdit(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "aaa\n", "b.md", "bbb\n"}})
	sess := NewSession(d.sock, nil)
	release := make(chan struct{})
	var holding atomic.Bool
	sess.SetBeforeCall(func(method string, params []any) {
		if method == "doc.write" && holding.Load() {
			<-release
		}
	})
	r := runTUI(t, sess, Options{})
	r.waitListed(t, 2)
	r.openByPicker(t, "a.md")
	r.waitFile(t, "a.md")
	r.typeInEditor(t, "X")
	r.waitTyped(t)
	holding.Store(true)
	onLoop(r, func() bool { r.h.closeShownBuffer(); return true })
	r.s.WaitForText(t, "unsaved file")
	r.keys(t, key('s'))
	r.s.WaitForText(t, "saving a.md")
	r.typeInEditor(t, "Y") // while the save is held
	// the keys are the loop's to process: release the save only once the editor holds the edit and
	// is back in Normal mode (its own mode: the status line repaints after it)
	r.s.WaitFor(t, "the newer edit in the editor", func(string) bool {
		return strings.Contains(r.editorText(), "Y") && onLoop(r, func() bool { return r.h.core.Mode() == editor.ModeNormal })
	})
	holding.Store(false)
	close(release)
	r.waitSaveAnswer(t, "changed again while it was saved")
	if n := r.file(); n.path != "a.md" || !n.dirty || !strings.Contains(r.editorText(), "Y") {
		t.Fatalf("after the save: %s, dirty %v, text %q", n.path, n.dirty, r.editorText())
	}
	r.keys(t, key('s')) // save the newer edit too; then the close goes ahead
	r.waitSave(t, "a.md closed", func() bool {
		return onLoop(r, func() bool { return r.h.bufferOf(feature.FileRef{WS: "kb", Path: "a.md"}) == nil })
	})
	if got := d.read(t, "kb", "a.md"); !strings.Contains(got, "Y") || !strings.Contains(got, "X") {
		t.Errorf("a.md %q", got)
	}
}

// TestAFailedReloadKeepsTheEditsUnsaved: Reload from the conflict dialog marks the file clean only
// once the disk's version is in the editor; a file gone by then leaves the edits guarded, the file
// marked deleted on disk.
func TestAFailedReloadKeepsTheEditsUnsaved(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "one\n", "b.md", "b\n"}})
	r := attached(t, d)
	r.openByPicker(t, "a.md")
	r.waitFile(t, "a.md")
	d.write(t, "kb", "a.md", "theirs\n")
	r.typeInEditor(t, "mine ")
	r.keys(t, decltest.Ctrl('s'))
	r.waitSaveAnswer(t, "file changed on disk")
	if err := d.fs["kb"].Remove(context.Background(), "a.md"); err != nil {
		t.Fatal(err)
	}
	r.keys(t, key('r'))
	r.s.WaitForText(t, "a.md was deleted on disk") // gone by the time Reload read it
	if n := r.file(); !n.dirty || !strings.Contains(r.editorText(), "mine") {
		t.Fatalf("after the failed reload: dirty %v, text %q", n.dirty, r.editorText())
	}
	onLoop(r, func() bool { r.h.closeShownBuffer(); return true })
	r.s.WaitForText(t, "unsaved file") // still guarded: closing it asks
}

func TestProgressText(t *testing.T) {
	t.Parallel()
	const qwen = "ollama|qwen3-embedding:4b|sha256:1|2560"
	for _, c := range []struct {
		p    progress
		want string
	}{
		{progress{}, ""},
		{progress{docs: 3, pending: 7}, "indexing ███░░░░░░░ 3/10"},
		{progress{docs: 10, emb: embedProgress{on: true, texts: 20, pending: 4}}, "embedding - ████████░░ 16/20"},
		{progress{pending: 5, spin: 2, emb: embedProgress{on: true, texts: 10, pending: 2}}, "indexing ░░░░░░░░░░ 0/5 · embedding | ████████░░ 8/10"},
		// a switch: the target's fill, not the active model's (which has nothing left)
		{progress{docs: 10, spin: 1, emb: embedProgress{on: true, texts: 40, target: qwen, targetPending: 30}}, "switching to qwen3-embedding:4b \\ ██░░░░░░░░ 10/40"},
		// the provider failing: no spinner, it is waiting
		{progress{docs: 10, emb: embedProgress{on: true, texts: 10, pending: 5, failing: true}}, "embedding ! █████░░░░░ 5/10"},
		{progress{docs: 10, emb: embedProgress{on: true, texts: 10, pending: 5, queueState: "waiting", waitingFor: "GlobalKB"}}, "embedding waiting for GlobalKB"},
		{progress{docs: 10, emb: embedProgress{on: true, texts: 10, pending: 5, queueState: "paused"}}, "embedding paused by workspace setting"},
		{progress{docs: 10, emb: embedProgress{on: true, texts: 10, target: qwen, targetPending: 5, queueState: "paused"}}, "embedding paused by workspace setting"},
		// each names the workspace it is for; waiting, the workspace the queue is processing
		{progress{ws: "TeamKB", docs: 3, pending: 7}, "indexing TeamKB ███░░░░░░░ 3/10"},
		{progress{ws: "TeamKB", docs: 10, emb: embedProgress{on: true, texts: 20, pending: 4}}, "embedding TeamKB - ████████░░ 16/20"},
		{progress{ws: "TeamKB", docs: 10, spin: 1, emb: embedProgress{on: true, texts: 40, target: qwen, targetPending: 30}}, "switching TeamKB to qwen3-embedding:4b \\ ██░░░░░░░░ 10/40"},
		{progress{ws: "TeamKB", docs: 10, emb: embedProgress{on: true, texts: 10, pending: 5, queueState: "waiting", waitingFor: "GlobalKB"}}, "embedding GlobalKB · TeamKB waits"},
	} {
		if got := progressText(inEnglish{}, c.p); got != c.want {
			t.Errorf("%+v: %q, want %q", c.p, got, c.want)
		}
	}
}

// TestSemanticOnline: semantic search is online with a provider in use, its model not mid-switch,
// its last call answered; offline otherwise.
func TestSemanticOnline(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		e    embedProgress
		want bool
	}{
		{embedProgress{}, false},
		{embedProgress{on: true}, true},
		{embedProgress{on: true, pending: 3}, true}, // still embedding, but answering
		{embedProgress{on: true, target: "ollama|b||4"}, false},
		{embedProgress{on: true, failing: true}, false},
		{embedProgress{on: true, semantic: "off"}, false},
		{embedProgress{on: true, queueState: "paused"}, false},
	} {
		if got := c.e.online(); got != c.want {
			t.Errorf("%+v: online %v, want %v", c.e, got, c.want)
		}
	}
}

// TestProgressWhileIndexing: while the daemon indexes, the status line shows a bar of the files
// done; when it ends it says so once, and the files, listed mid-scan, are listed again whole: the
// pickers' and the explorer's.
func TestProgressWhileIndexing(t *testing.T) {
	t.Parallel()
	var notes []string
	for i := range 40 {
		notes = append(notes, fmt.Sprintf("n%02d.md", i), "note\n")
	}
	// the scan stops after five files until the test has looked at it mid-way
	hold := newScanHold(5)
	d := startDaemonWith(t, "", map[string][]string{"kb": notes}, daemonOpts{hold: hold})
	r := runTUI(t, NewSession(d.sock, nil), Options{})
	r.s.WaitFor(t, "the bar", func(sc string) bool { return strings.Contains(sc, "indexing ") && strings.Contains(sc, "/40") })
	// the explorer, opened on kb mid-scan: what is indexed so far
	r.leader(t, 'e')
	r.s.WaitForText(t, "explorer")
	r.keys(t, enter())
	under := func() int {
		return onLoop(r, func() int { return r.h.explorer.Model.RowCount(&tuidecl.Index{Row: 0}) })
	}
	r.s.WaitFor(t, "kb listed", func(string) bool {
		return onLoop(r, func() bool { _, ok := r.h.explorer.Paths["kb"]; return ok })
	})
	if n := under(); n >= 40 {
		t.Fatalf("the explorer had %d notes mid-scan: the cell needs a partial list", n)
	}
	hold.release()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(r.s.String(), "indexed 40 files") {
		if time.Now().After(deadline) {
			t.Fatalf("indexing never ended on screen:\n%s", r.s.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	r.waitListed(t, 40)
	if sc := r.s.String(); strings.Contains(sc, "indexing ") {
		t.Errorf("the bar stayed:\n%s", sc)
	}
	r.s.WaitFor(t, "the explorer listed again, whole", func(string) bool { return under() == 40 })
}

// TestOnePollAfterSwitches: switching workspace (as a reconnect does) starts the next workspace's
// poll, and the old one's pending timer starts nothing: status is asked about once a second.
func TestOnePollAfterSwitches(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"alpha": {"a.md", "a\n"}, "beta": {"b.md", "b\n"}})
	sess := NewSession(d.sock, nil)
	var polls atomic.Int32
	sess.SetBeforeCall(func(method string, params []any) {
		if method == "index.status" {
			polls.Add(1)
		}
	})
	r := runTUI(t, sess, Options{})
	r.waitAttached(t, "alpha")
	time.Sleep(1500 * time.Millisecond) // a poll's timer is pending now
	for _, ws := range []string{"beta", "alpha"} {
		r.h.p.Post(func() { r.h.enter(ws) })
		r.waitAttached(t, ws)
		time.Sleep(300 * time.Millisecond)
	}
	polls.Store(0)
	time.Sleep(3200 * time.Millisecond)
	// one loop polls 3 or 4 times in 3.2 s; each leaked one adds as many
	if n := polls.Load(); n > 4 {
		t.Errorf("%d status polls in 3.2 s after two switches: more than one poll loop", n)
	}
}

// numbered is a workspace with an id (daemonOpts.ids).
type numbered struct {
	rpc.Workspace
	id int64
}

func (w numbered) ID() int64   { return w.id }
func (w numbered) UID() string { return fmt.Sprint("uid-", w.id) }

// goneWorkspaces is a set some of whose workspaces go while it is served (daemonOpts.gone).
type goneWorkspaces struct {
	rpc.Workspaces
	gone func(name string) bool
}

func (g goneWorkspaces) List() []rpc.Workspace {
	return slices.DeleteFunc(slices.Clone(g.Workspaces.List()), func(w rpc.Workspace) bool { return g.gone(w.Name()) })
}

func (g goneWorkspaces) Get(name string) (rpc.Workspace, bool) {
	if g.gone(name) {
		return nil, false
	}
	return g.Workspaces.Get(name)
}

// notReadyWorkspaces answers its first lookups with a workspace that cannot serve yet.
type notReadyWorkspaces struct {
	rpc.Workspaces
	left atomic.Int32
}

func (n *notReadyWorkspaces) Get(name string) (rpc.Workspace, bool) {
	if n.left.Add(-1) >= 0 {
		return rpc.Static(rpc.WorkspaceInfo{Name: name, Err: errors.New("not ready yet")}), true
	}
	return n.Workspaces.Get(name)
}
