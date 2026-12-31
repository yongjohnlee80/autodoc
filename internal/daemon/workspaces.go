// Package daemon is what --serve runs over the store: the workspaces it holds, each served by an
// indexer and a follower of its own, and changed while the daemon runs by the workspace verbs.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yongjohnlee80/golib/logger"
	"github.com/yongjohnlee80/golib/search/embed"
	"github.com/yongjohnlee80/golib/vfs"

	"github.com/yongjohnlee80/autodoc/core/docs"
	"github.com/yongjohnlee80/autodoc/core/follow"
	"github.com/yongjohnlee80/autodoc/core/fsbounds"
	"github.com/yongjohnlee80/autodoc/core/index"
	"github.com/yongjohnlee80/autodoc/core/registrations"
	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/workspace"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// Workspaces is the daemon's rpc.Workspaces: the store's workspaces, each served by an indexer
// and a follower of its own while it is open.
type Workspaces struct {
	db   *store.Store
	ctx  context.Context
	opts Options

	// chg serialises the changes — Add, Rename, Remove, SetEmbedding, OpenAll — each a sequence over
	// the store and the served set that must not interleave with another, and it guards
	// opts.Provider. mu guards only the map, and is never held across a stop or a start: a change
	// that takes seconds (a provider handed to every workspace) must not hold up List, Get, and with
	// them every search, listing and status, while it runs.
	chg    sync.Mutex
	mu     sync.Mutex
	served map[string]*served // by name

	// what index.status reports as warming up, under mu: a provider being set up for every
	// workspace, and the workspaces restarting to take one
	setup      string
	restarting map[string]bool
	queue      *embeddingQueue
	// schemas are the workspaces' frontmatter schemas, by workspace id, under mu: each outlives its
	// workspace's restarts, so the last valid schema survives a pattern or provider change.
	schemas map[int64]*schemaHolder
	texts   map[int64]*textExtensions // the workspaces' own plain-text extensions, by id, under mu
	// collided is what each workspace's text extensions last collided with, by id, under mu: a
	// collision is logged once, not at every restart
	collided map[int64]string

	// slots is the one limit on embedding requests in flight, across every provider (override.go)
	slots chan struct{}
	// overrides are the providers workspaces use instead of the daemon's, built once each, by the
	// provider's name, under mu; build makes one (the Embedding's, with its key and meter)
	overrides map[string]embed.Provider
	// overrideGen counts each provider's edits (providerChanged), under mu: a build begun before
	// one is never kept (override)
	overrideGen map[string]uint64
	build       func(ctx context.Context, name string) (embed.Provider, error)

	// todoStores lists the todo registry (under mu), stores is what every workspace's modes read of
	// it, and modes are the workspaces' graph_only settings by id (under mu):
	// docs/decisions/todos.md#graph-only-indexing
	todoStores  TodoStores
	stores      atomic.Pointer[registry]
	storesDirty chan struct{} // TodoStoresChanged's signal to the reader, one pending at most
	// storesWant counts TodoStoresChanged's calls, storesDone the count the reader had seen when
	// its last read (and the revalidation after it) finished; storesRead closes when it does, or
	// when a read fails, and is made anew (TodoStoresSettled, readForStart). storesReader says the
	// reader runs (SetTodoStores).
	storesWant, storesDone atomic.Int64
	// storesTried is the count the reader had seen when its last read was tried, read or not
	// (readForStart)
	storesTried  atomic.Int64
	storesRead   chan struct{}
	storesReader bool
	// varsDisagree is how each served workspace's variables in the index disagree with the todo
	// system's, by id, under mu (checkVars): none while they agree. varsSuspect is a disagreement
	// seen once and not yet said: it is said when the next comparison sees it again.
	varsDisagree, varsSuspect map[int64]string
	// storesRevalidate says the stores' last revalidation failed, so the reader does it again even
	// when the registry reads the same (the reader's own). revalidateAll, when set (a test), is
	// what revalidating every served workspace does.
	storesRevalidate bool
	revalidateAll    func() error
	varsStamps       map[string]string // each variable file's size and modification time, the reader's alone
	modes            map[int64]*modes
}

// The warming-up reasons index.status reports, beside a follower's first scan (its "starting").
const (
	warmRestarting = "restarting with the new embedding provider"
)

// SetWarming says a provider is being set up for every workspace ("" when none is): the probe
// that loads its model can take a while, and clients say so rather than look idle.
func (m *Workspaces) SetWarming(reason string) {
	m.mu.Lock()
	m.setup = reason
	m.mu.Unlock()
}

// warming is what workspace name is waiting on, for index.status: nothing once it is ready.
func (m *Workspaces) warming(name string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	if m.setup != "" {
		out = append(out, m.setup)
	}
	if m.restarting[name] {
		out = append(out, warmRestarting)
	}
	return out
}

// served is one workspace as it runs: what the API sees, and how to stop it.
type served struct {
	id       int64
	uid      string // the store's, read with its row: a list never answers without it for a moment
	override string // the provider it uses instead of the daemon's, by name; "" for the daemon's
	// root, include and exclude are as it was opened with; err is why it could not be opened
	root string
	// canon is where root leads on the disk (canonicalDir), asked once as it was opened: the
	// spelling the todo registry holds for it. "" for one that could not be opened, or whose root
	// the disk could not resolve.
	canon            string
	include, exclude []string
	err              error
	// the rest is nil or zero for one that could not be opened
	ix            *index.Indexer
	docs          *docs.Docs
	files         *docs.Docs             // every file of the root, admitted or not: a bounded file.*'s (docs/decisions/contract.md#a-gated-scripts-files-stay-in-the-workspace)
	fsys          vfs.FS                 // the root, golib vfs/local (os.Root) behind the guard: workspace.scaffold writes through it, borrowed, never closed there
	name          atomic.Pointer[string] // its name now, for the guard: a rename moves it
	follower      *follow.Follower
	schema        *schemaHolder
	text          *textExtensions
	sectionTokens int    // as stored when it started
	policy        string // as stored when it started
	provider      rpc.ProviderChoice
	ctx           context.Context
	halt          func() // stops its indexer and follower; its root stays open; nil for one not opened
	stop          func() // halts it and closes its root; nil for one not opened
	// held, when not nil, closes once its indexer and follower may run (start): until then a
	// revalidation leaves it to the first pass (revalidate)
	held <-chan struct{}
	// view is the workspace as rpc reads it, under its name now (m.mu): a rename gives it a new
	// view, so a request already holding the old one keeps the name it began with
	view *view
}

// spec is s as a config workspace, under its name now, for serving it again.
func (s *served) spec() workspace.Spec {
	return workspace.Spec{Name: s.view.name, Root: s.root, Include: s.include, Exclude: s.exclude}
}

// Options are how the daemon serves a workspace.
type Options struct {
	Poll             time.Duration // the follower's listing interval
	Provider         embed.Provider
	Log              logger.Logger
	MaxEmbedRequests int // across the daemon, 1 by default, 2 maximum
	// BatchDelay is the indexer's (0: its default); tests shorten it.
	BatchDelay time.Duration
	// Databases offers a workspace's source and destination databases (core/edition): when false,
	// Configure refuses them and Capabilities says so.
	Databases bool
	// Registrations are the build's chunkers and deriver
	// (docs/decisions/search.md#registered-chunkers-and-derivers); nil: none, the community build.
	Registrations *registrations.Table
	// Rank is the re-ranking stage every workspace's indexer wraps its searches in
	// (docs/decisions/search.md#re-ranking-with-one-global-ranker): the daemon's one Holder, the texts
	// the ranker reads, and whether a search is ranked or refused.
	Rank index.Rank
	// Guard holds a gated script's calls to their bounds
	// (docs/decisions/contract.md#a-gated-scripts-files-stay-in-the-workspace): every served
	// workspace's files are reached through it. nil: every bounded call is refused.
	Guard *fsbounds.Guard
	// Operations is this build's KB_OPERATIONS.md as a scaffold writes it, stamped with the managed
	// version: each workspace's start brings an older root copy up to it (refreshOperations). nil:
	// none is refreshed.
	Operations func() []byte
}

// New is the workspaces of db, served until ctx ends. Nothing is served until OpenAll.
func New(ctx context.Context, db *store.Store, o Options) *Workspaces {
	if o.MaxEmbedRequests <= 0 {
		o.MaxEmbedRequests = 1
	}
	o.MaxEmbedRequests = min(o.MaxEmbedRequests, 2)
	slots := make(chan struct{}, o.MaxEmbedRequests)
	o.Provider = withSharedSlots(o.Provider, slots)
	if o.Log == nil {
		o.Log = logger.New()
	}
	m := &Workspaces{db: db, ctx: ctx, opts: o, served: map[string]*served{}, restarting: map[string]bool{},
		schemas: map[int64]*schemaHolder{}, texts: map[int64]*textExtensions{}, collided: map[int64]string{}, slots: slots,
		overrides: map[string]embed.Provider{}, overrideGen: map[string]uint64{}, modes: map[int64]*modes{}, storesDirty: make(chan struct{}, 1), storesRead: make(chan struct{}),
		varsDisagree: map[int64]string{}, varsSuspect: map[int64]string{}}
	m.queue = newEmbeddingQueue(m)
	if o.Guard != nil {
		o.Guard.SetServed(m.boundsRoots)
	}
	return m
}

// boundsRoots are the workspaces served now, opened or not, for the guard: the innermost holding a
// path anchors its hidden rule.
func (m *Workspaces) boundsRoots() []fsbounds.Root {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]fsbounds.Root, 0, len(m.served))
	for name, s := range m.served {
		out = append(out, fsbounds.Root{Name: name, Dir: s.root})
	}
	return out
}

// pastDefaultExcludes are the exclude patterns a workspace was given by default before the
// current default: one stored with exactly one of them never chose its patterns, so it is moved to
// the current default when the daemon starts, as a workspace added today would have it. Patterns
// anyone changed are never touched.
var pastDefaultExcludes = [][]string{
	{".git/**"}, // before v0.1.4 added **/node_modules/**
}

// OpenAll serves every workspace the store has. One whose root cannot be opened is listed with its
// error, and served once it is added again. A workspace still on a past default exclude moves to
// the current one first.
//
// Every workspace is opened first, its indexer and follower held, and the todo registry is read
// again once they are all served: the variables a document resolves with are keyed by its
// workspace's root, which the todo system knows only for a served workspace. So the first pass
// after a start resolves every $NAME ref with its workspace's variables, and a document an older
// build indexed with others is re-indexed by its indexer version
// (docs/decisions/todos.md#resolving-refs-in-every-document).
func (m *Workspaces) OpenAll() error {
	m.chg.Lock()
	defer m.chg.Unlock()
	ws, err := m.db.Workspaces(m.ctx)
	if err != nil {
		return err
	}
	for i, w := range ws {
		if !pastDefault(w.Exclude) {
			continue
		}
		if err := m.db.SetWorkspaceExclude(m.ctx, w.ID, workspace.DefaultExclude()); err != nil {
			logger.Warning(m.opts.Log, err, "workspace kept its old default exclude: "+w.Name)
			continue
		}
		ws[i].Exclude = workspace.DefaultExclude()
		logger.Info(m.opts.Log, logger.Fields{"event": "workspace moved to the current default exclude",
			"workspace": w.Name, "exclude": workspace.DefaultExclude()})
	}
	held := make(chan struct{})
	for _, w := range ws {
		s := m.serveHeld(w.ID, deref(w.UID), workspace.Spec{Name: w.Name, Root: w.Root, Include: w.Include, Exclude: w.Exclude}, held)
		m.mu.Lock()
		m.served[w.Name] = s
		m.mu.Unlock()
	}
	m.readForStart()
	close(held)
	m.queue.start()
	m.noteTodoExcluded()
	return nil
}

func pastDefault(exclude []string) bool {
	for _, past := range pastDefaultExcludes {
		if slices.Equal(exclude, past) {
			return true
		}
	}
	return false
}

// serve starts a stored workspace, or lists it with the error that kept it from starting.
func (m *Workspaces) serve(id int64, uid string, c workspace.Spec) *served {
	return m.serveHeld(id, uid, c, nil)
}

// serveHeld is serve, its indexer and follower held until held closes (start's).
func (m *Workspaces) serveHeld(id int64, uid string, c workspace.Spec, held <-chan struct{}) *served {
	s, err := m.start(id, uid, c, held)
	if err != nil {
		logger.Warning(m.opts.Log, err, "workspace not served: "+c.Name)
		s = &served{id: id, uid: uid, root: c.Root, include: c.Include, exclude: c.Exclude, err: err}
		s.view = &view{m: m, s: s, name: c.Name}
	}
	return s
}

// startFault, when set by this package's tests, fails a start before anything opens. Production
// code never sets it.
var startFault func(name string) error

// start opens a workspace's root and starts its indexer and follower. With held, they begin only
// once it closes, so a start can make its workspace served before its first pass (OpenAll, Add); a
// halt or stop before then ends them unstarted. nil: at once.
func (m *Workspaces) start(id int64, uid string, c workspace.Spec, held <-chan struct{}) (*served, error) {
	if startFault != nil {
		if err := startFault(c.Name); err != nil {
			return nil, err
		}
	}
	sectionTokens, err := m.db.SectionTokens(m.ctx, id)
	if err != nil {
		return nil, err
	}
	policy, err := m.db.EmbeddingPolicy(m.ctx, id)
	if err != nil {
		return nil, err
	}
	if c.Include == nil {
		c.Include = workspace.DefaultInclude()
	}
	if c.Exclude == nil {
		c.Exclude = workspace.DefaultExclude()
	}
	schemaPath, err := m.db.SchemaPath(m.ctx, id)
	if err != nil {
		return nil, err
	}
	stored, err := m.db.TextExtensions(m.ctx, id)
	if err != nil {
		return nil, err
	}
	graphOnly, todoSearch, err := m.db.WorkspaceModes(m.ctx, id)
	if err != nil {
		return nil, err
	}
	md := m.modesFor(id, graphOnly, todoSearch)
	text := m.textExtensionsFor(id)
	text.store(stored)
	m.noteCollisions(id, c.Name, stored)
	ws, err := workspace.Open(c)
	if err != nil {
		return nil, err
	}
	// the root is open: where it leads is asked once, here, and that spelling is what the todo
	// registry's stores and variables are compared with (modes, the excluded stores) and what the
	// index takes beside the configured one. The configured root stays the workspace's own: its
	// row, its guard, what it is listed as.
	canon, err := canonicalDir(c.Root)
	if err != nil {
		logger.Warning(m.opts.Log, err, "workspace "+c.Name+": where its root leads could not be read: its todo stores and variables are looked up by the root as configured")
		canon = ""
	}
	md.setRoot(diskRoot(c.Root, canon))
	// the schema is read before the indexer runs, so its first pass compares the right fingerprint
	sh := m.schemaHolder(id, c.Root)
	sh.setPath(schemaPath)
	sh.watch(m.ctx, schemaPoll)
	override, provider, providerErr := m.providerOf(id)
	ix := index.New(index.NewStore(m.db, id), ws.FS,
		index.WithMatch(ws.Matcher.Match), index.WithModes(md.mode), index.WithRoot(c.Root), index.WithCanonicalRoot(canon),
		index.WithProvider(provider), index.WithBatching(0, m.opts.BatchDelay),
		index.WithLogger(m.opts.Log), index.WithWorkspace(c.Name), index.WithSchema(sh.get),
		index.WithTextExtensions(text.load), index.WithRegistrations(m.opts.Registrations), index.WithRank(m.opts.Rank),
		index.WithClock(m.db.Clock()), index.WithExternalEmbedding(func() { m.queue.wakeWorkspace(c.Name) }))
	ix.SetSemanticPaused(!m.queue.setPolicy(c.Name, policy))
	f := follow.New(ws.FS, ix, ix, follow.WithPollInterval(m.opts.Poll), follow.WithMatch(ws.Matcher.Match),
		follow.WithExcluded(ws.Matcher.Excluded))
	ix.SetRescanner(f) // index.reindex(ws, "") finds the files the index lacks through the follower
	ctx, cancel := context.WithCancel(m.ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if !released(ctx, held) {
			return
		}
		if err := ix.Run(ctx); err != nil && ctx.Err() == nil {
			logger.Error(m.opts.Log, err, "indexer stopped: "+c.Name)
		}
	}()
	go func() {
		defer wg.Done()
		if !released(ctx, held) {
			return
		}
		_ = f.Run(ctx)
	}()
	halt := func() {
		cancel()
		wg.Wait()
	}
	stop := func() {
		halt()
		_ = ws.Close()
	}
	s := &served{id: id, uid: uid, override: override, root: c.Root, canon: canon, include: c.Include, exclude: c.Exclude,
		ix: ix, follower: f, schema: sh, text: text, sectionTokens: sectionTokens, policy: policy,
		provider: rpc.ProviderChoice{Override: override, Err: errText(providerErr)},
		ctx:      ctx, halt: halt, stop: stop, held: held}
	s.name.Store(&c.Name)
	// every request reaches the files through the guard; the indexer and the follower, which no
	// request drives, read the root as it is
	s.fsys = m.opts.Guard.Wrap(func() string { return *s.name.Load() }, c.Root, ws.FS)
	s.docs = docs.New(s.fsys, ws.Matcher.Match, docs.WithTextExtensions(text.load), docs.WithRegistrations(m.opts.Registrations.Kinds()),
		docs.WithDeriver(m.opts.Registrations))
	s.files = docs.New(s.fsys, nil, docs.WithRegistrations(m.opts.Registrations.Kinds()), docs.WithDeriver(m.opts.Registrations))
	s.view = &view{m: m, s: s, name: c.Name}
	m.refreshOperations(c.Name, s.fsys)
	return s, nil
}

// isHeld reports whether s's indexer and follower still wait to run (start's held).
func (s *served) isHeld() bool {
	if s.held == nil {
		return false
	}
	select {
	case <-s.held:
		return false
	default:
		return true
	}
}

// released waits until held closes (nil: at once) and reports whether the start goes on: false
// once ctx ended first, a halt before the workspace began.
func released(ctx context.Context, held <-chan struct{}) bool {
	if held == nil {
		return true
	}
	select {
	case <-held:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

// schemaHolder is workspace id's schema holder, made on its first start.
func (m *Workspaces) schemaHolder(id int64, root string) *schemaHolder {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.schemas[id]
	if !ok {
		h = newSchemaHolder(root, func() { m.revalidate(id) })
		h.onFileChange = func() { m.event(id, "workspace.schema", "file changed") }
		m.schemas[id] = h
	}
	return h
}

// event logs a change the daemon itself saw (no client caused it) about workspace id.
func (m *Workspaces) event(id int64, kind, detail string) {
	m.mu.Lock()
	name := ""
	for n, s := range m.served {
		if s.id == id {
			name = n
		}
	}
	m.mu.Unlock()
	if _, err := m.db.AppendEvent(m.ctx, store.Event{Kind: kind, Workspace: name, Detail: detail}); err != nil {
		logger.Warning(m.opts.Log, err, "logging event "+kind)
	}
}

// revalidate queues the files of workspace id that its new schema applies to.
func (m *Workspaces) revalidate(id int64) error {
	m.mu.Lock()
	var ix *index.Indexer
	for _, s := range m.served {
		if s.id == id && s.stop != nil && !s.isHeld() {
			ix = s.ix
		}
	}
	m.mu.Unlock()
	if ix == nil {
		return nil // not started yet, or held: its first pass compares the new fingerprint itself
	}
	if err := ix.Revalidate(m.ctx); err != nil {
		logger.Warning(m.opts.Log, err, "revalidating files after a schema change")
		return err
	}
	return nil
}

// SetSchema names a workspace's frontmatter schema file ("" for none) and reads it at once: a valid
// one becomes active and revalidates the files; an invalid one is reported, and the last valid
// schema stays active until the file is fixed.
func (m *Workspaces) SetSchema(ctx context.Context, name, path string) (rpc.SchemaStatus, error) {
	path = strings.TrimSpace(path)
	m.chg.Lock()
	defer m.chg.Unlock()
	m.mu.Lock()
	s, ok := m.served[name]
	var h *schemaHolder
	if ok {
		h = m.schemas[s.id]
	}
	m.mu.Unlock()
	if !ok {
		return rpc.SchemaStatus{}, fmt.Errorf("%w: %s", store.ErrNoWorkspace, name)
	}
	if err := m.db.SetWorkspaceSchema(ctx, s.id, path); err != nil {
		return rpc.SchemaStatus{}, err
	}
	if h == nil {
		return rpc.SchemaStatus{Path: path}, nil // not served (its root is gone): read when it is
	}
	h.setPath(path)
	return h.status(), nil
}

// restartHook, when set by this package's tests, runs in SetEmbedding after a workspace's indexer
// and follower stopped and before its replacement starts. Production code never sets it.
var restartHook func(name string)

// SetEmbedding gives every workspace the provider p (nil: none, search by words): each served one
// is stopped and started again with it, its index as it was. While one restarts, the API keeps
// answering from the one stopping — its store reads and its root stay usable — so searches,
// listings and status never wait for the restart; the old root closes once the new one is in.
func (m *Workspaces) SetEmbedding(p embed.Provider) {
	m.chg.Lock()
	defer m.chg.Unlock()
	m.queue.stop()
	defer m.queue.start()
	if cap(m.slots) != m.opts.MaxEmbedRequests {
		m.slots = make(chan struct{}, m.opts.MaxEmbedRequests) // the limit was configured since
	}
	m.opts.Provider = withSharedSlots(p, m.slots)
	m.mu.Lock()
	running := make(map[string]*served, len(m.served))
	for name, s := range m.served {
		if s.override != "" {
			continue // it embeds with its own provider, which this does not change
		}
		running[name] = s
		if s.halt != nil {
			m.restarting[name] = true // until its replacement is in: index.status says so
		}
	}
	m.mu.Unlock()
	for name, s := range running {
		if s.halt == nil {
			continue // not served: its root is gone
		}
		s.halt()
		if restartHook != nil {
			restartHook(name)
		}
		next := m.serve(s.id, s.uid, s.spec())
		m.mu.Lock()
		m.served[name] = next
		delete(m.restarting, name)
		m.mu.Unlock()
		s.stop() // the halt is done; this closes the old root
		m.rootChanged(s, next)
	}
}

// SetSectionTokens changes one workspace's chunk budget and reindexes that workspace.
func (m *Workspaces) SetSectionTokens(ctx context.Context, name string, tokens int) error {
	m.chg.Lock()
	defer m.chg.Unlock()
	m.mu.Lock()
	s, ok := m.served[name]
	m.mu.Unlock()
	if !ok {
		return store.ErrNoWorkspace
	}
	if err := m.db.SetWorkspaceSectionTokens(ctx, s.id, tokens); err != nil {
		return err
	}
	if s.ix != nil {
		if err := s.ix.Reindex(ctx, ""); err != nil { // never refused: only the store unread
			logger.Warning(m.opts.Log, err, logger.Fields{"event": "index.reindex.failed", "workspace": name})
		}
	}
	return nil
}

// SetPatterns validates and swaps a workspace's matcher, follower and indexer together.
func (m *Workspaces) SetPatterns(ctx context.Context, name string, include, exclude []string) error {
	if include == nil {
		include = []string{}
	}
	for _, pattern := range append(append([]string(nil), include...), exclude...) {
		if err := workspace.ValidPattern(pattern); err != nil {
			return fmt.Errorf("%w: pattern %q: %v", workspace.ErrInvalidSpec, pattern, err)
		}
	}
	m.chg.Lock()
	defer m.chg.Unlock()
	m.mu.Lock()
	old, ok := m.served[name]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %s", store.ErrNoWorkspace, name)
	}
	candidate := workspace.Spec{Name: name, Root: old.root, Include: include, Exclude: exclude}
	if err := checkRoot(candidate); err != nil {
		return err
	}
	if err := m.db.SetWorkspacePatterns(ctx, old.id, include, exclude); err != nil {
		return err
	}
	return m.restartWithPatterns(ctx, name, old, candidate)
}

// restartWithPatterns serves workspace name again under the patterns the store now holds for it,
// candidate's: its follower and indexer are stopped and started anew. When the new ones cannot
// start, the store gets old's patterns back and old's are served again. m.chg is held.
func (m *Workspaces) restartWithPatterns(ctx context.Context, name string, old *served, candidate workspace.Spec) error {
	m.queue.stop()
	defer m.queue.start()
	if old.stop != nil {
		old.stop()
	}
	held := make(chan struct{})
	next, err := m.start(old.id, old.uid, candidate, held)
	if err != nil {
		rollbackErr := m.db.SetWorkspacePatterns(context.WithoutCancel(ctx), old.id, old.include, old.exclude)
		restored := m.serve(old.id, old.uid, workspace.Spec{Name: name, Root: old.root, Include: old.include, Exclude: old.exclude})
		m.mu.Lock()
		m.served[name] = restored
		m.mu.Unlock()
		m.rootChanged(old, restored)
		return errors.Join(err, rollbackErr)
	}
	m.mu.Lock()
	m.served[name] = next
	m.mu.Unlock()
	if rootMoved(old, next) {
		// its root came back, or leads elsewhere now: the registry learns it before its first
		// pass, as at a start
		m.readForStart()
	}
	close(held)
	return nil
}

// Focus gives the workspace the queue's next available batch. Calls from the
// TUI refresh a short lease; other clients keep using their search priority.
func (m *Workspaces) Focus(name string) error {
	m.mu.Lock()
	s, ok := m.served[name]
	m.mu.Unlock()
	if !ok || s.ix == nil {
		return store.ErrNoWorkspace
	}
	if m.queue.focusWorkspace(name) {
		s.ix.SetSemanticPaused(false)
	}
	return nil
}

// SetEmbeddingPolicy changes a workspace's queue admission and lexical gating.
func (m *Workspaces) SetEmbeddingPolicy(ctx context.Context, name, policy string) error {
	m.chg.Lock()
	defer m.chg.Unlock()
	m.mu.Lock()
	s, ok := m.served[name]
	m.mu.Unlock()
	if !ok {
		return store.ErrNoWorkspace
	}
	if err := m.db.SetWorkspaceEmbeddingPolicy(ctx, s.id, policy); err != nil {
		return err
	}
	m.applyPolicy(name, s, policy)
	return nil
}

// applyPolicy gives the embedding queue workspace name's stored policy, pausing its semantic work
// when the queue will not fill it.
func (m *Workspaces) applyPolicy(name string, s *served, policy string) {
	active := m.queue.setPolicy(name, policy)
	if s.ix != nil {
		s.ix.SetSemanticPaused(!active)
	}
}

// Replacing is the model a switch is replacing: the active model of a served workspace whose
// target is another; "" when none is switching.
func (m *Workspaces) Replacing(ctx context.Context) string {
	m.mu.Lock()
	var ixs []*index.Indexer
	for _, s := range m.served {
		if s.stop != nil {
			ixs = append(ixs, s.ix)
		}
	}
	m.mu.Unlock()
	for _, ix := range ixs {
		if st, err := ix.Status(ctx); err == nil && st.Embeddings != nil && st.Embeddings.Target != "" {
			return st.Embeddings.Model
		}
	}
	return ""
}

// StopAll stops every workspace, for the daemon's shutdown.
func (m *Workspaces) StopAll() {
	m.queue.stop()
	m.mu.Lock()
	all := m.served
	m.served = map[string]*served{}
	m.mu.Unlock()
	for _, s := range all {
		if s.stop != nil {
			s.stop()
		}
	}
}

func (m *Workspaces) List() []rpc.Workspace {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]rpc.Workspace, 0, len(m.served))
	for _, s := range m.served {
		out = append(out, s.view)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

func (m *Workspaces) Get(name string) (rpc.Workspace, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.served[name]
	if !ok {
		return nil, false
	}
	return s.view, true
}

// Add checks the workspace, records it, and serves it. The root must be a directory; the name and
// the root must be the store's only ones.
func (m *Workspaces) Add(ctx context.Context, c workspace.Spec) (rpc.Workspace, error) {
	c, err := workspace.Normalize(c)
	if err != nil {
		return nil, err
	}
	m.chg.Lock()
	defer m.chg.Unlock()
	m.mu.Lock()
	_, taken := m.served[c.Name]
	m.mu.Unlock()
	if taken {
		return nil, fmt.Errorf("%w: %s", store.ErrTaken, c.Name)
	}
	// the root is checked before anything is recorded: a workspace is never stored unservable
	if err := checkRoot(c); err != nil {
		return nil, err
	}
	row, err := m.db.AddWorkspace(ctx, c.Name, c.Root, c.Include, c.Exclude)
	if err != nil {
		return nil, err
	}
	held := make(chan struct{})
	s, err := m.start(row.ID, deref(row.UID), c, held)
	if err != nil {
		// the root went away between the check and the start: undo the row
		_ = m.db.RemoveWorkspace(context.WithoutCancel(ctx), row.ID)
		return nil, err
	}
	m.mu.Lock()
	m.served[c.Name] = s
	m.mu.Unlock()
	// a new workspace can own todo stores and has variables: the registry the modes read is read
	// again, served, before its first pass, which then resolves its refs with them
	m.readForStart()
	close(held)
	m.queue.start()
	m.queue.wakeWorkspace(c.Name)
	return s.view, nil
}

func checkRoot(c workspace.Spec) error {
	ws, err := workspace.Open(c)
	if err != nil {
		return err
	}
	return ws.Close()
}

// Rename gives a workspace a new name: one row. Its indexer keeps running.
func (m *Workspaces) Rename(ctx context.Context, name, to string) error {
	if err := workspace.ValidName(to); err != nil {
		return err
	}
	m.chg.Lock()
	defer m.chg.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.served[name]
	if !ok {
		return fmt.Errorf("%w: %s", store.ErrNoWorkspace, name)
	}
	if name == to {
		return nil
	}
	if _, taken := m.served[to]; taken {
		return fmt.Errorf("%w: %s", store.ErrTaken, to)
	}
	if err := m.db.RenameWorkspace(ctx, s.id, to); err != nil {
		return err
	}
	m.renameServed(name, to, s)
	return nil
}

// renameServed serves s, renamed in the store, under its new name. m.chg and m.mu are held.
func (m *Workspaces) renameServed(name, to string, s *served) {
	s.view = &view{m: m, s: s, name: to}
	s.name.Store(&to)
	m.queue.rename(name, to)
	delete(m.served, name)
	m.served[to] = s
}

// Remove stops serving a workspace, then deletes it and, by the schema's cascade, its index, in
// one transaction. Its files are not touched. A delete that fails (the request cancelled, the
// store's write refused) leaves the workspace as it was: stored, and served again. Once it is gone,
// the todo registry is read again: a store recorded to it now belongs to the workspace containing
// it, or to none (docs/decisions/todos.md#which-workspace-a-store-belongs-to), and the other
// workspaces' documents re-resolve with that.
func (m *Workspaces) Remove(ctx context.Context, name string) error {
	m.chg.Lock()
	defer m.chg.Unlock()
	m.queue.stop()
	defer m.queue.start()
	m.mu.Lock()
	s, ok := m.served[name]
	m.mu.Unlock()
	if !ok || !workspace.IsMeant(ctx, s.uid) {
		return fmt.Errorf("%w: %s", store.ErrNoWorkspace, name)
	}
	if s.stop != nil {
		s.stop() // nothing writes its rows while they go
	}
	err := m.db.RemoveWorkspace(ctx, s.id)
	var back *served
	if err != nil && !errors.Is(err, store.ErrNoWorkspace) {
		back = m.serve(s.id, s.uid, s.spec())
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if back != nil {
		m.served[name] = back
		m.rootChanged(s, back)
	} else { // the store no longer has it
		delete(m.served, name)
		m.queue.forget(name)
		if h := m.schemas[s.id]; h != nil {
			h.stop()
			delete(m.schemas, s.id)
		}
		delete(m.texts, s.id)
		delete(m.varsDisagree, s.id)
		delete(m.varsSuspect, s.id)
		m.TodoStoresChanged()
	}
	return err
}

var _ rpc.Workspaces = (*Workspaces)(nil)
