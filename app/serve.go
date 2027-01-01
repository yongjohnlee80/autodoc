package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yongjohnlee80/golib/logger"
	"github.com/yongjohnlee80/golib/search/rank"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/crewmail/sqlitecrewmail"
	"github.com/yongjohnlee80/autodoc/core/docs"
	"github.com/yongjohnlee80/autodoc/core/edition"
	"github.com/yongjohnlee80/autodoc/core/fsbounds"
	"github.com/yongjohnlee80/autodoc/core/inbox"
	"github.com/yongjohnlee80/autodoc/core/index"
	"github.com/yongjohnlee80/autodoc/core/mail"
	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/todo"
	"github.com/yongjohnlee80/autodoc/core/todo/sqlitejournal"
	"github.com/yongjohnlee80/autodoc/core/worksession"
	"github.com/yongjohnlee80/autodoc/core/workspace"
	serving "github.com/yongjohnlee80/autodoc/internal/daemon"
	"github.com/yongjohnlee80/autodoc/internal/endpoint"
	"github.com/yongjohnlee80/autodoc/internal/fileowner"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/internal/localfs"
	"github.com/yongjohnlee80/autodoc/internal/proctree"
	"github.com/yongjohnlee80/autodoc/internal/profiling"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// errAlreadyServing is this store's daemon already answering, on this endpoint or the one its
// lease-info names: this process serves nothing, and exits 0.
var errAlreadyServing = errors.New("autodoc is already serving")

// runServe is --serve (docs/decisions/contract.md#the-daemons-start-order): bind the endpoint, open
// the store (its lease makes this the only daemon serving it), open every workspace in it and start
// its indexer and follower (the follower watches, then reconciles), and serve the API until ctx
// ends or a client says sys.shutdown. The subsystems start in serveSteps' order, and each pushes
// how to stop what it started: they stop in reverse, the lease-info first and the socket last,
// whether serving ended or a later step failed. level, when not "", is --log-level, over the
// config's [log] level.
func runServe(ctx context.Context, configPath string, out io.Writer, b build, prof *profiling.Profiler, level logger.Severity) error {
	e, err := endpoint.Load(configPath)
	if err != nil {
		return err
	}
	p, err := e.Paths()
	if err != nil {
		return err
	}
	if level == "" {
		level = e.Config.Log.Severity()
	}
	d := &process{ctx: ctx, out: out, b: b, e: e, p: p, prof: prof, log: logger.New(logger.WithWriter(out), logger.WithMinLevel(level))}
	defer d.stops.unwind()
	for _, step := range serveSteps {
		if err := step.start(d); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "autodoc %s serving msgpack-RPC on %s\n", b.version, p.Socket)
	return d.srv.Run(ctx)
}

// process is a --serve process as its steps build it.
type process struct {
	ctx   context.Context
	out   io.Writer
	b     build
	prof  *profiling.Profiler // the process's monitor (--profile, sys.profile); nil: none
	e     *endpoint.Endpoints
	p     endpoint.Paths
	log   logger.Logger
	stops stack

	ln      net.Listener
	db      *store.Store
	storeID string
	wsCtx   context.Context
	ranking *serving.Ranking
	ws      *serving.Workspaces
	emb     *serving.Embedding
	files   *rpc.Disks
	guard   *fsbounds.Guard // a gated script's bounds (docs/decisions/contract.md#a-gated-scripts-files-stay-in-the-workspace), over every workspace's files
	srv     *rpc.Server
	deps    *moduleDeps     // the modules' dependencies, built with the workspaces
	mods    []module.Module // the modules, built before any workspace starts
}

// serveSteps are --serve's subsystems in the order they start.
var serveSteps = []struct {
	name  string
	start func(*process) error
}{
	{"socket", (*process).bind},
	{"store", (*process).openStore},
	{"workspaces", (*process).startWorkspaces},
	{"files", (*process).openFiles},
	{"rpc", (*process).buildServer},
}

// stack is how to stop what a daemon started, run in reverse by unwind.
type stack []func()

func (s *stack) push(stop func()) { *s = append(*s, stop) }

func (s *stack) unwind() {
	for i := len(*s) - 1; i >= 0; i-- {
		(*s)[i]()
	}
	*s = nil
}

// bind makes the state and data directories (the socket's, with no runtime directory, and the
// store's) and binds the endpoint. An endpoint held by this store's daemon is errAlreadyServing.
func (d *process) bind() error {
	sock := d.p.Socket
	if err := d.e.MakeStateDir(); err != nil {
		return err
	}
	if err := d.e.MakeDataDir(); err != nil {
		return err
	}
	ln, err := ipc.Listen(sock, func(err error) { logger.Warning(d.log, err, "refused a connection") })
	if errors.Is(err, ipc.ErrInUse) {
		probeCtx, cancel := context.WithTimeout(d.ctx, 3*time.Second)
		info, perr := rpc.Probe(probeCtx, ipc.Network, sock)
		cancel()
		switch {
		case perr != nil:
			return fmt.Errorf("bind %s: in use by something that is not an autodoc: %v", sock, perr)
		case servesPaths(info, d.p):
			return fmt.Errorf("%w on %s (version %s); this process is not serving", errAlreadyServing, sock, info.Version)
		default:
			return fmt.Errorf("bind %s: in use by an autodoc %s (protocol %d) that is not serving %s", sock, info.Version, info.Protocol, d.p.StoreName())
		}
	}
	if err != nil {
		return fmt.Errorf("bind %s: %w", sock, err)
	}
	d.ln = ln
	d.stops.push(ln.Remove)
	// a start refused after the bind (a damaged store, a step that fails) closes the listener before
	// Remove, as Remove asks: no server was made to close it, and on Windows a pipe left open keeps
	// its name, so the next daemon finds it taken by a listener nobody accepts on. A served start's
	// server has closed it already; a second Close is nothing.
	d.stops.push(func() { _ = ln.Close() })
	return nil
}

// startCheckWait bounds the store's quick_check at the daemon's start (store.WithStartCheckWait):
// a var, so a cell can make a store's check run past it.
var startCheckWait = store.StartCheckWait

// damageEventWait bounds the store.damaged event's write (verifyStore); appendDamageEvent writes it.
// Both vars, so a cell can hold the writer.
var (
	damageEventWait   = 2 * time.Second
	appendDamageEvent = func(ctx context.Context, db *store.Store, e store.Event) error {
		_, err := db.AppendEvent(ctx, e)
		return err
	}
)

// openStore opens the store, taking its lease, and applies its schema scripts.
func (d *process) openStore() error {
	if d.p.Postgres() {
		return d.openPostgresStore()
	}
	storePath := d.p.Store
	noteOldIndexes(d.p.StateDir, storePath, d.out)
	db, err := store.Open(d.ctx, storePath, store.WithStartCheckWait(startCheckWait))
	if errors.Is(err, store.ErrBusy) {
		// the store's daemon serves on another endpoint: a config naming another socket for the
		// same store finds it there, through the lease-info, and leaves it be
		if addr, ok := endpoint.Verified(d.ctx, storePath); ok {
			return fmt.Errorf("%w on %s, for %s; this process is not serving", errAlreadyServing, addr, storePath)
		}
		// the lease is held and no lease-info says by whom: the daemon before this one is closing
		// (it removes its lease-info first and lets go of the lease last). Wait for it rather than
		// exit and leave the client that started this process with no daemon at all.
		if _, lerr := store.ReadLeaseInfo(storePath); errors.Is(lerr, fs.ErrNotExist) {
			db, err = openAfterPredecessor(d.ctx, storePath)
		}
	}
	if errors.Is(err, store.ErrDamaged) {
		// not served: writing on a damaged store spreads the damage (AM-4)
		return fmt.Errorf("%w; this daemon does not serve it. `autodoc --check-store` reports it whole, and docs/ops/backup-and-restore.md says how to restore it from a backup", err)
	}
	if err != nil {
		return err
	}
	d.db = db
	d.stops.push(func() { _ = db.Close() })
	if d.storeID, err = store.Identity(storePath); err != nil {
		return err
	}
	if st := db.Schema(); len(st.Pending) > 0 {
		fmt.Fprintf(d.out, "store %s: schema scripts applied: %s\n", storePath, strings.Join(st.Pending, ", "))
	}
	for _, w := range db.Schema().Warnings {
		logger.Warning(d.log, nil, w)
	}
	return nil
}

// openPostgresStore opens the store on PostgreSQL [store] names (docs/decisions/store.md#the-daemon-on-postgresql),
// waiting out its predecessor's lease for at most the lease's length: released, it opens at once;
// held by a daemon that was killed, once it expires. The first wait is logged with its holder, and a
// store still held after it is another daemon's, which this process leaves be.
func (d *process) openPostgresStore() error {
	loc, err := d.e.StoreLocation()
	if err != nil {
		return err
	}
	db, err := store.OpenAtWaiting(d.ctx, loc, func(err error) {
		logger.Notice(d.log, fmt.Sprintf("%v: waiting for it to be let go", err))
	}, store.WithStartCheckWait(startCheckWait))
	if errors.Is(err, store.ErrBusy) {
		return fmt.Errorf("%w; another daemon serves it, and this process is not serving", err)
	}
	if err != nil {
		return err
	}
	d.db = db
	d.stops.push(func() { _ = db.Close() })
	if d.storeID, err = db.ID(); err != nil {
		return err
	}
	if st := db.Schema(); len(st.Pending) > 0 {
		fmt.Fprintf(d.out, "store (PostgreSQL, schema %s): schema scripts applied: %s\n", loc.Schema, strings.Join(st.Pending, ", "))
	}
	for _, w := range db.Schema().Warnings {
		logger.Warning(d.log, nil, w)
	}
	return nil
}

// newGuard is fsbounds.NewGuard, a var so a cell can make it fail as a folder that cannot be
// resolved would.
var newGuard = fsbounds.NewGuard

// startWorkspaces starts the ranker and the embedding provider, then every workspace in the store.
// They stop in reverse: the workspaces, their context, then the provider's and the ranker's last
// calls are written before the store closes.
func (d *process) startWorkspaces() error {
	cfg, b, db := d.e.Config, d.b, d.db
	// a gated script never reaches the daemon's own: the store's folder, STATE, and its config and the
	// folder beside it (lua/, plugins/ and the rest the TUI loads), whichever workspace holds them
	var err error
	if d.guard, err = newGuard(filepath.Dir(d.p.Store), d.p.StateDir, d.e.ConfigPath, filepath.Dir(d.e.ConfigPath)); err != nil {
		return err
	}
	wsCtx, stopWorkspaces := context.WithCancel(d.ctx)
	d.wsCtx = wsCtx
	// one ranker for the daemon (docs/decisions/search.md#re-ranking-with-one-global-ranker), set up
	// before any workspace starts, so each first search is ranked
	holder := &rank.Holder{}
	d.ranking = serving.NewRanking(db, holder, serving.Supplied{Ranker: b.rank.Ranker, Window: b.rank.Window}, d.log)
	d.ranking.Start(wsCtx)
	d.stops.push(d.ranking.Wait)
	d.ws = serving.New(wsCtx, db, serving.Options{Poll: cfg.Follow.PollInterval.Duration, Log: d.log,
		MaxEmbedRequests: cfg.EmbeddingQueue.MaxInflight, Databases: edition.Databases, Registrations: b.reg,
		Rank: index.Rank{Source: holder, Texts: b.rank.Texts, Required: b.rank.Required}, Guard: d.guard,
		Operations: managedOperations})
	// the modules, the todo system first among them, before any workspace starts: a workspace's
	// index reads the todo stores, so its first pass indexes their tasks graph-only
	// (docs/decisions/todos.md#graph-only-indexing)
	d.deps = &moduleDeps{store: db, storeID: d.storeID, workspaces: d.ws, journal: sqlitejournal.New(db), log: d.log,
		onStores: d.ws.TodoStoresChanged, storesSettled: d.ws.TodoStoresSettled}
	d.mods = modules(d.deps)
	// the todo system holds each store's directory open while it serves: released before the store
	// closes, and after the workspaces and the daily refresh stop (stops unwind last first)
	d.stops.push(func() { _ = d.deps.todos.Close() })
	d.ws.SetTodoStores(todoStores(d.deps.todos))
	// the provider the preferences name, before any workspace starts, so each starts with it
	d.emb = serving.NewEmbedding(db, d.ws, d.log)
	d.emb.Start(wsCtx)
	d.stops.push(d.emb.Wait)
	d.stops.push(stopWorkspaces)
	d.stops.push(d.ws.StopAll)
	// the reserved profiles the crew's mail needs (the daemon's, which sends every notice, and the
	// human's), made once; then the wake scheduler, which phase 1d starts here
	if err := d.deps.mail.EnsureReserved(d.ctx); err != nil {
		return err
	}
	d.startWakes()
	d.reclaimBridges()
	d.sweepMail(cfg.Mail.KeepHandled.Duration, cfg.Sessions.KeepEvents.Duration)
	if err := d.ws.OpenAll(); err != nil {
		return err
	}
	// every workspace keeps only its active and target models' vectors; the store is compacted
	// once (docs/decisions/store.md#a-workspace-keeps-two-models-vectors): in the background, while
	// the daemon serves
	go d.ws.SweepModels(wsCtx)
	if len(d.ws.List()) == 0 {
		logger.Warning(d.log, nil, "no workspace yet: add one in the TUI's workspace manager (autodoc --ui, then w) or with workspace.add")
	}
	return nil
}

// startWakes starts the wake scheduler (docs/decisions/crew.md#wakers-and-the-wake-scheduler) for
// this daemon run, its stop pushed onto the daemon's.
func (d *process) startWakes() {
	s, stop := startScheduler(d.ctx, d.deps.crew, crewWakers(d.deps.crew), d.log)
	d.stops.push(stop)
	d.stops.push(addLateWakers(d.ctx, s, d.log))
}

// reclaimBridges is the daemon's own look for the crew's orphaned helpers
// (docs/decisions/crew.md#crew-bridges), every crew.ReclaimEvery for as long as the daemon serves:
// each helper it ends is journaled (bridgeReclaimed). On a system whose processes it can't read it
// stops at its first look. It stops before the store closes.
func (d *process) reclaimBridges() {
	ctx, cancel := context.WithCancel(d.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// NOTE: an orphaned helper announces nothing (its owner is gone): it is found only by
		// looking, every crew.ReclaimEvery; ctx ends the loop.
		t := time.NewTicker(crew.ReclaimEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				if !d.reclaimOnce(ctx, now, d.deps.crew.Reclaim) {
					return
				}
			}
		}
	}()
	d.stops.push(func() { cancel(); <-done })
}

// sweepMailEvery is how often the daemon deletes mail handled longer ago than mail.keep_handled.
const sweepMailEvery = 24 * time.Hour

// sweepMail deletes the crew's handled mail older than keep
// (docs/decisions/crew.md#handled-mail-is-kept-for-a-window): once as the daemon starts, then every
// sweepMailEvery, for as long as it serves, each sweep in short batched writes. It stops, a sweep in
// progress ended, before the store closes.
func (d *process) sweepMail(keep, keepEvents time.Duration) {
	ctx, cancel := context.WithCancel(d.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// NOTE: mail ages past the window with no event to announce it: it is swept on a timer, once
		// at the start and then every sweepMailEvery; ctx ends the loop.
		t := time.NewTicker(sweepMailEvery)
		defer t.Stop()
		for {
			d.sweepMailOnce(ctx, keep)
			if err := d.deps.work.Sweep(ctx, keepEvents); err != nil && ctx.Err() == nil {
				logger.Warning(d.log, err, "sweeping old sessions' events")
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	d.stops.push(func() { cancel(); <-done })
}

// sweepMailOnce is one sweep of sweepMail's: what it deleted is logged, and a failed sweep warned
// of, the next one coming as usual.
func (d *process) sweepMailOnce(ctx context.Context, keep time.Duration) {
	swept, err := d.deps.mail.Sweep(ctx, keep)
	switch {
	case err != nil && ctx.Err() == nil:
		logger.Warning(d.log, err, "sweeping handled mail")
	case swept.Messages > 0 || swept.Changes > 0:
		logger.Info(d.log, logger.Fields{"event": "mail.swept", "messages": swept.Messages, "changes": swept.Changes, "kept": keep.String()})
	}
}

// reclaimOnce is one look of reclaimBridges' (reclaim, the crew's Reclaim): each helper it ended
// journaled. keepLooking is false only on a system whose processes it can't read (ErrNoBridges); a
// look that failed is warned of, and the next one comes as usual.
func (d *process) reclaimOnce(ctx context.Context, now time.Time,
	reclaim func(context.Context, time.Time) ([]crew.Reclaimed, error)) (keepLooking bool) {
	reclaimed, err := reclaim(ctx, now)
	if errors.Is(err, crew.ErrNoBridges) {
		logger.Info(d.log, "orphaned crew helpers aren't reclaimed here: the daemon reads the machine's processes on Linux only")
		return false
	}
	if err != nil {
		logger.Warning(d.log, err, "the look for orphaned crew helpers")
		return true
	}
	for _, r := range reclaimed {
		bridgeReclaimed(d.deps, r)
	}
	return true
}

// bridgeReclaimed journals one helper the daemon's look ended, in sys.events (crew.bridge_reclaimed):
// what it was, whose, why it was an orphan, and how it ended.
func bridgeReclaimed(d *moduleDeps, r crew.Reclaimed) {
	owner := r.Row.Owner
	if owner == "" {
		owner = r.Row.Session
	}
	outcome := r.Outcome
	if r.Outcome == crew.KilledIncomplete {
		outcome = fmt.Sprintf("%s, %d still running", r.Outcome, r.Survivors)
	}
	if r.Err != nil {
		outcome = "failed: " + r.Err.Error()
		logger.Warning(d.log, r.Err, fmt.Sprintf("reclaiming the orphaned %s %d", r.Row.Kind, r.Row.PID))
	}
	detail := strings.Join(slices.DeleteFunc([]string{r.Row.Kind + " " + strconv.Itoa(r.Row.PID), owner, r.Row.Why, outcome},
		func(s string) bool { return s == "" }), " · ")
	if _, err := d.store.AppendEvent(context.Background(), store.Event{Kind: "crew.bridge_reclaimed", Detail: detail}); err != nil {
		logger.Warning(d.log, err, "logging event crew.bridge_reclaimed")
	}
}

// crewWakers are the wakers serve has at once, by endpoint kind, for the daemon's user: Claude's;
// agy's, which reads each endpoint's token from m (held in memory, never stored); and OpenCode's.
// Phase 3 brings them one CLI at a time; a session whose kind has none is watch-only, reached by
// crew.wait and the inbox. A waker that depends on what is installed is a late one (lateWakers).
func crewWakers(m *crew.Manager) map[string]crew.Waker {
	return map[string]crew.Waker{"claude": crew.NewClaudeWaker(os.Getuid(), peerProc), "agy": crew.NewAgyWaker(m.EndpointSecret),
		"opencode": crew.NewOpenCodeWaker(os.Getuid(), peerProc)}
}

// peerProc is crew's PeerProc from the kernel's peer credentials: c's peer must run as this user
// (ipc.Check), and its process (ipc.PeerPID) is answered as its reference (crew.ProcRef).
func peerProc(c net.Conn) (string, error) {
	if err := ipc.Check(c); err != nil {
		return "", err
	}
	pid, err := ipc.PeerPID(c)
	if err != nil {
		return "", err
	}
	return crew.ProcRef(pid)
}

// lateWakers find the wakers that depend on what is installed, each by probing its CLI: Codex's,
// when the codex CLI has the queue it wakes through. They run in the background once the scheduler
// has started, so serve never waits on a probe and Claude's waker never waits on Codex; each joins
// the scheduler when found. A variable so the app's tests can empty it and never run the host's
// tools.
var lateWakers = map[string]func(context.Context) crew.Waker{
	"codex": func(ctx context.Context) crew.Waker { return codexWaker(ctx, os.Getuid(), codexBin(ctx)) },
}

// addLateWakers runs each late waker's probe in the background and adds what it finds to s; the
// answer waits for the probes (each bounded by probeTimeout and probeWaitDelay, and ended by ctx).
func addLateWakers(ctx context.Context, s *crew.Scheduler, log logger.Logger) (wait func()) {
	var wg sync.WaitGroup
	for kind, find := range lateWakers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if w := find(ctx); w != nil && ctx.Err() == nil {
				s.AddWaker(kind, w)
				logger.Info(log, "the wake scheduler wakes "+kind+" sessions too")
			}
		}()
	}
	return wg.Wait
}

// The bounds of a capability probe: probeTimeout for the run, then probeWaitDelay for its output
// once it is killed, so a child that keeps the pipe (a shim, a wrapper) can't hold the probe longer.
const (
	probeTimeout   = 5 * time.Second
	probeWaitDelay = time.Second
)

// probeOutput runs bin with args, within the probe's bounds, and answers its standard output.
func probeOutput(ctx context.Context, bin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := proctree.NoWindow(exec.CommandContext(ctx, bin, args...))
	cmd.WaitDelay = probeWaitDelay
	return cmd.Output()
}

// codexBin is the codex CLI: mise's, as this machine installs its tools, else the first on PATH;
// "" when there is none.
func codexBin(ctx context.Context) string {
	if out, err := probeOutput(ctx, "mise", "which", "codex"); err == nil {
		if bin := strings.TrimSpace(string(out)); bin != "" {
			return bin
		}
	}
	bin, _ := exec.LookPath("codex")
	return bin
}

// codexWaker is Codex's waker for user uid when bin is a codex CLI with the queue subcommand it wakes
// through (`codex queue --thread`), else nil: no waker, so Codex sessions stay watch-only.
func codexWaker(ctx context.Context, uid int, bin string) crew.Waker {
	if bin == "" {
		return nil
	}
	out, err := probeOutput(ctx, bin, "queue", "--help")
	if err != nil || !strings.Contains(string(out), "--thread") {
		return nil
	}
	return crew.NewCodexWaker(uid, bin, fileowner.OwnedBy)
}

// startScheduler makes the wake scheduler for a fresh run id, and answers it and how to stop it.
// Making it is enough for the long-polls: every committed wake change pokes it, and its Watch serves
// mail.wait, crew.wait and inbox.watch. Its loop, which reserves and makes wake attempts, runs only
// when it starts with a waker: it reserves only the kinds wakers serve, so with none it would have
// nothing to do. A late waker (AddWaker) joins a running loop; serve's always starts with Claude's.
func startScheduler(ctx context.Context, c *crew.Manager, wakers map[string]crew.Waker, log logger.Logger, opts ...crew.SchedulerOption) (*crew.Scheduler, func()) {
	opts = append([]crew.SchedulerOption{crew.WithWakeErrors(func(err error) { logger.Warning(log, err, "the wake scheduler") }),
		crew.WithWakeFailures(func(ep crew.Endpoint, err error) {
			logger.Warning(log, err, fmt.Sprintf("the wake scheduler: waking the %s session %s", ep.Kind, ep.Session))
		})}, opts...)
	s := c.NewScheduler(newRunID(), wakers, opts...)
	if len(wakers) == 0 {
		logger.Info(log, "the wake scheduler waits for its wakers (phase 3): mail is received when agents ask")
		return s, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Warning(log, err, "the wake scheduler stopped")
		}
	}()
	return s, func() { cancel(); <-done }
}

// newRunID is a fresh random id: this daemon run's, which the scheduler's attempts carry, so the
// next run recovers what this one left in flight.
func newRunID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24+)
	return hex.EncodeToString(b[:])
}

// openFiles opens a local peer's files outside every workspace
// (docs/decisions/editor.md#files-outside-every-workspace): the whole disk, every file. On Unix
// that is the one tree at "/"; on Windows each drive or share is its own, opened when a path on it
// is first asked for.
func (d *process) openFiles() error {
	d.files = rpc.LocalDisks(d.log, docs.WithRegistrations(d.b.reg.Kinds()), docs.WithDeriver(d.b.reg))
	d.stops.push(d.files.Close)
	return nil
}

// buildServer builds the API over every subsystem and the modules, then says where it serves in
// the lease-info beside the store: the lease and the socket are both this process's now.
func (d *process) buildServer() error {
	b, db := d.b, d.db
	d.srv = rpc.New(d.ws, b.version, rpc.WithListener(d.ln), rpc.WithLogger(d.log), rpc.WithPreferences(db), rpc.WithEmbeddings(d.emb), rpc.WithEvents(db), rpc.WithStoreCheck(db),
		rpc.WithRegistrations(b.reg.Tables()), rpc.WithRankers(d.ranking), rpc.WithStoreID(d.storeID), rpc.WithStoreLocation(d.p.Engine, d.p.Schema), rpc.WithDisks(d.files), rpc.WithGuard(d.guard),
		rpc.WithTaskFiles(taskFiles(d.deps.todos)), rpc.WithModules(d.mods...), rpc.WithProfiler(d.prof), rpc.WithOwnDirs(d.ownDirs()))
	d.refreshTodos(d.deps.todos)
	if d.p.Postgres() {
		// no lease-info: a store on PostgreSQL has no folder to keep one beside, and its clients find
		// its daemon on their configured socket
		d.verifyStore()
		return nil
	}
	li := store.LeaseInfo{StoreID: d.storeID, StorePath: d.p.Store, Addr: d.p.Socket, PID: int64(os.Getpid()), Instance: d.srv.Instance(),
		Version: b.version, Protocol: rpc.Protocol, MinProtocol: rpc.MinProtocol, Since: time.Now().UTC()}
	if err := store.WriteLeaseInfo(d.p.Store, li); err != nil {
		logger.Warning(d.log, err, "the lease-info was not written: a client with another socket for this store will not find this daemon")
	}
	instance := d.srv.Instance()
	d.stops.push(func() { _ = store.RemoveLeaseInfo(d.p.Store, instance) })
	d.verifyStore()
	return nil
}

// verifyStore finishes the start's quick_check on a reader, for a store whose check did not finish
// in its wait (store.Unverified, AM-4): the daemon serves meanwhile. Damage found: every write is
// refused at once, the store is marked so the next start checks it whole and refuses it, the
// damage is logged and recorded as the store.damaged event, and the daemon stops.
func (d *process) verifyStore() {
	if !d.db.Unverified() {
		return
	}
	ctx, cancel := context.WithCancel(d.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r, err := d.db.QuickCheck(ctx)
		if err != nil {
			if ctx.Err() == nil {
				logger.Warning(d.log, err, "the store's start check did not finish: autodoc --check-store checks it")
			}
			return
		}
		if r.OK() {
			return
		}
		dmg := &store.DamagedError{Path: d.p.Store, Report: r}
		d.srv.RefuseWrites(fmt.Sprintf("%s; this daemon refuses writes and stops. `autodoc --check-store` reports it, and docs/ops/backup-and-restore.md says how to restore it from a backup", dmg))
		logger.Error(d.log, dmg, "the store is damaged: refusing writes and stopping")
		if err := d.db.MarkDamaged(r); err != nil {
			logger.Warning(d.log, err, "the store's damage was not marked for the next start")
		}
		d.srv.RequestShutdown() // first: the event below is best effort, and never holds the stop
		// NOTE: the event's write waits on the store's one writer, which may be held: it gets
		// damageEventWait, then the daemon stops without it (the log and the mark say it all)
		ectx, cancel := context.WithTimeout(context.WithoutCancel(ctx), damageEventWait)
		defer cancel()
		if err := appendDamageEvent(ectx, d.db, store.Event{Kind: "store.damaged", Detail: dmg.Error()}); err != nil {
			logger.Warning(d.log, err, "the store.damaged event was not recorded")
		}
	}()
	d.stops.push(func() { cancel(); <-done })
}

// refreshTodos runs the todo system's daily refresh of claimed stores
// (docs/decisions/todos.md#task-rules-and-the-daily-refresh) for as long as the daemon serves. It
// stops, its refresh in progress ended, before the store closes.
func (d *process) refreshTodos(m *todo.Manager) {
	ctx, cancel := context.WithCancel(d.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.RefreshDaily(ctx)
	}()
	d.stops.push(func() { cancel(); <-done })
}

// moduleDeps are what the modules' handlers use. nil builds the modules for their contracts alone
// (--contracts), which never touch them.
type moduleDeps struct {
	store      *store.Store
	storeID    string // the store's identity, which a session context names (crew.whoami)
	workspaces rpc.Workspaces
	journal    todo.Journal // the todos' change log, in the store
	log        logger.Logger

	todos *todo.Manager // the todo system modules built, for its daily refresh
	// the crew, its mail and the human's inbox
	// (docs/decisions/crew.md#the-crew-registry-and-durable-mail), on one store
	crew  *crew.Manager
	work  *worksession.Manager
	mail  *mail.Manager
	inbox *inbox.Manager
	polls *crew.LongPolls // the three's one long-poll limiter
	// onStores is told a todo store was registered, moved or removed, or its variables changed: the
	// workspaces read the stores again (docs/decisions/todos.md#which-paths-are-graph-only). nil: no
	// one is.
	onStores func()
	// storesSettled is waited on after each todo verb: it returns once the workspaces have read every
	// stores change (read-your-writes for doc.validate and the index).
	storesSettled func(context.Context) error
}

// modules are the daemon's core Modules, the one list of them: runServe serves them, and
// --contracts and AGENTS.md's tables list them.
func modules(d *moduleDeps) []module.Module {
	if d == nil {
		return []module.Module{todo.New(nil, nil, nil), crew.New(nil), mail.New(nil, nil), inbox.New(nil, nil, nil), worksession.New(nil, nil)}
	}
	opts := []todo.Option{todo.WithLogger(d.log), todo.WithEvents(func(e todo.Event) { todoEvent(d, e) }),
		todo.WithReach(func(ctx context.Context, crew, name string) (todo.Reach, error) {
			return assignReach(ctx, d, crew, name)
		})}
	if d.onStores != nil {
		opts = append(opts, todo.WithStoresChanged(d.onStores)) // the workspaces read the stores again
	}
	if d.storesSettled != nil {
		opts = append(opts, todo.WithStoresSettled(d.storesSettled))
	}
	if home, err := os.UserHomeDir(); err == nil {
		opts = append(opts, todo.WithHome(home)) // $HOME and a ref's leading ~ (docs/decisions/todos.md#where-a-variables-value-comes-from)
	}
	d.todos = todo.New(serving.TodoRoots{Workspaces: d.workspaces}, serving.TodoDisk{Log: d.log}, d.journal, opts...)
	crewModules(d)
	d.work = worksession.New(d.store, crew.ProcGone)
	return []module.Module{d.todos, d.crew, d.mail, d.inbox, d.work}
}

// crewModules builds the crew, mail and inbox modules on one store
// (docs/decisions/crew.md#three-modules-and-one-protocol): every transaction is crew's, mail's and
// the inbox's at once, so a verb's guard, crew's change and mail's effect commit together. Mail
// authenticates through crew, and crew ends a session's mail through mail (its SessionEnder), so
// mail's port to crew is set once crew exists. A committed write tells the human feed's waiters
// (inbox.Feed) and, when it changed a wake row, the wake scheduler and every long-poll (crew's
// Poke). One limiter caps each connection's long-polls across the three modules.
func crewModules(d *moduleDeps) {
	feed := inbox.NewFeed()
	polls := crew.NewLongPolls()
	d.polls = polls
	st := sqlitecrewmail.New(d.store, sqlitecrewmail.WithSignals(crew.Signals{Feed: feed.Notify,
		Wake: func() { d.crew.Poke() }}))
	port := &crewPort{}
	d.mail = mail.New(st.Mail(), port, mail.WithLongPolls(polls))
	d.crew = crew.New(st, crew.WithSessionEnder(d.mail), crew.WithStoreID(d.storeID), crew.WithLongPolls(polls),
		crew.WithRefusals(func(r crew.Registration, err error) {
			logger.Warning(d.log, err, fmt.Sprintf("crew.register refused: %s@%s (%s, epoch %d, instance %s)", r.Codename, r.Scope, r.Kind, r.Epoch, r.Instance))
		}))
	port.Manager = d.crew
	// inbox.forward asks the todo system who made an assignment (docs/decisions/todos.md#an-assignment-says-who-made-it)
	d.inbox = inbox.New(st.Inbox(), d.mail, feed, inbox.WithLongPolls(polls), inbox.WithAssigners(d.todos.AssignedBy))
}

// crewPort is mail's port to crew (mail.Crew), set once crew is built: the two depend on each
// other. It embeds the crew Manager, so the port follows whatever mail.Crew asks of crew.
type crewPort struct{ *crew.Manager }

// assignReach is the todo system's WithReach: where mail to the bare name from the crew scope crew
// goes, as mail.Reach resolves it (docs/decisions/todos.md#an-assignment-says-who-it-reaches). The
// todo system is built before mail, so it reads d.mail when an assignment asks, never at New.
func assignReach(ctx context.Context, d *moduleDeps, crew, name string) (todo.Reach, error) {
	if d.mail == nil {
		return todo.Reach{}, errors.New("app: no mail to resolve an assignee with")
	}
	r, err := d.mail.Reach(ctx, crew, name)
	if err != nil {
		return todo.Reach{}, err
	}
	return todo.Reach{State: string(r.State), Address: r.Address, Candidates: r.Candidates}, nil
}

// todoEvent records in sys.events what the todo system saw beyond its verbs' own events: an
// ambiguous change, a blocked store move, a consumer dropped, a root registered, a daily refresh
// that changed a store or failed.
func todoEvent(d *moduleDeps, e todo.Event) {
	detail := strings.Join(slices.DeleteFunc([]string{e.Path, e.ID, e.Detail}, func(s string) bool { return s == "" }), " · ")
	if _, err := d.store.AppendEvent(context.Background(), store.Event{Kind: e.Kind, Workspace: e.Workspace, Detail: detail}); err != nil {
		logger.Warning(d.log, err, "logging event "+e.Kind)
	}
}

// Contracts is the catalog of every verb this build serves, rpc's own and its modules', that filter
// names ("" or "*" for all, "domain.*", or a verb), at this build's protocol: built in this process,
// with no daemon. internal/contractsgen writes AGENTS.md's tables from it.
func Contracts(filter string) rpc.Catalog {
	return rpc.New(rpc.Fixed(), "", rpc.WithModules(modules(nil)...)).Catalog(rpc.Protocol, filter)
}

// writeContracts prints c as JSON, or as AGENTS.md's tables (md).
func writeContracts(w io.Writer, c rpc.Catalog, format string) error {
	switch format {
	case "json":
		b, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "%s\n", b)
		return err
	case "md":
		_, err := io.WriteString(w, c.Markdown())
		return err
	}
	return fmt.Errorf("--format %q: json or md", format)
}

// predecessorWait bounds how long a daemon waits for the one before it to let go of the store: its
// shutdown drains, stops every workspace and closes the store, well within a client's probe window
// (tui's 15 s).
var predecessorWait = 10 * time.Second

// openAfterPredecessor opens the store once the daemon closing it lets go of its lease, polling
// within predecessorWait. A daemon that comes up for the store meanwhile (its lease-info verified)
// is the one serving, and this process is not; a lease still held at the end is ErrBusy, as before.
func openAfterPredecessor(ctx context.Context, storePath string) (*store.Store, error) {
	deadline := time.Now().Add(predecessorWait)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
			// NOTE: polled, not waited on. The lease is another process's flock, and nothing tells this
			// one when it is released; a blocking flock could not be bounded by predecessorWait or ctx. A
			// try every 100 ms keeps a restart's handoff quick.
		case <-time.After(100 * time.Millisecond):
		}
		db, err := store.Open(ctx, storePath, store.WithStartCheckWait(startCheckWait))
		if !errors.Is(err, store.ErrBusy) {
			return db, err
		}
		if addr, ok := endpoint.Verified(ctx, storePath); ok {
			return nil, fmt.Errorf("%w on %s, for %s; this process is not serving", errAlreadyServing, addr, storePath)
		}
		if time.Now().After(deadline) {
			return nil, err
		}
	}
}

// servesPaths reports whether a probed daemon serves the store p names: a store on PostgreSQL by
// the engine and schema it says, a SQLite store by its file's identity (servesStore).
func servesPaths(info rpc.ProbeInfo, p endpoint.Paths) bool {
	if p.Postgres() {
		return endpoint.CheckPostgresStore("", p.Schema, info.Engine, info.Schema) == nil
	}
	return servesStore(info, p.Store)
}

// servesStore reports whether a probed daemon serves the store at storePath: its store_id is that
// store's identity. A daemon too old to say is not taken for it.
func servesStore(info rpc.ProbeInfo, storePath string) bool {
	id, err := store.Identity(storePath)
	return err == nil && info.StoreID != "" && info.StoreID == id
}

// noteOldIndexes says once where the index files of the builds before the store are: they are no
// longer read, and nothing deletes them, since a person may want them. A marker beside them keeps
// it to once.
func noteOldIndexes(stateDir, storePath string, out io.Writer) {
	dir := filepath.Join(stateDir, "workspaces")
	old, _ := filepath.Glob(filepath.Join(dir, "*", "index.db"))
	marker := filepath.Join(dir, ".noted")
	if len(old) == 0 {
		return
	}
	if _, err := os.Stat(marker); err == nil {
		return
	}
	fmt.Fprintf(out, "the per-workspace index files of earlier builds are no longer used (the index is in %s now); delete them when you like:\n", storePath)
	for _, f := range old {
		fmt.Fprintln(out, "  "+f)
	}
	_ = os.WriteFile(marker, []byte("the files beside this were noted as unused\n"), 0o600)
}

// taskFiles is the daemon's guard of a client's create in a todo store
// (docs/decisions/todos.md#a-tasks-file-is-written-at-one-path): a path shaped as a task file's
// place goes to the todo manager, which writes it under the lock of the store holding it, the one
// its own moves take, unless it is a second file of a task there (todo.Manager.CreateOnce). Any
// other path costs the shape's test alone.
func taskFiles(m *todo.Manager) rpc.TaskFiles {
	return func(ctx context.Context, abs string, content []byte, write func() error) (string, string, error) {
		if !todo.MayBeTaskFile(abs) {
			return "", "", write()
		}
		return m.CreateOnce(ctx, localfs.Resolve(abs), content, write) // the registry's directories are canonical
	}
}

// todoStores is the todo registry as the workspaces read it
// (docs/decisions/todos.md#which-paths-are-graph-only,
// docs/decisions/todos.md#resolving-refs-in-every-document): each store's id, directory and
// workspace, and every workspace's variables.
func todoStores(m *todo.Manager) serving.TodoStores {
	return func(ctx context.Context) (serving.TodoRegistry, error) {
		list, err := m.Stores(ctx)
		if err != nil {
			return serving.TodoRegistry{}, err
		}
		reg := serving.TodoRegistry{Stores: make([]serving.TodoStore, 0, len(list)), Check: todo.CheckFile, Effective: m.EffectiveVars}
		for _, s := range list {
			reg.Stores = append(reg.Stores, serving.TodoStore{ID: s.ID, Dir: s.Path, KB: s.KB})
		}
		if reg.Vars, err = m.AllEffectiveVars(ctx); err != nil {
			return serving.TodoRegistry{}, fmt.Errorf("the workspaces' variables: %w", err)
		}
		for _, root := range slices.Sorted(maps.Keys(reg.Vars)) {
			if root != "" {
				reg.Files = append(reg.Files, filepath.Join(root, todo.VarsFile))
			}
		}
		return reg, nil
	}
}

// ownDirs is AutoDoc's own folders, for the daemon to name a workspace root holding one or inside
// one (docs/decisions/contract.md#a-root-holding-autodocs-own-folders): the config file's folder
// (its Lua, plugins, themes, keymap), the state folder and the data folder (the store's). One that
// can't be resolved is left out.
func (d *process) ownDirs() []workspace.OwnDir {
	var out []workspace.OwnDir
	if d.e.ConfigPath != "" {
		if p, err := filepath.Abs(filepath.Dir(d.e.ConfigPath)); err == nil {
			out = append(out, workspace.OwnDir{Name: "config", Path: p})
		}
	}
	if p, err := d.e.StateDir(); err == nil {
		if p, err := filepath.Abs(p); err == nil {
			out = append(out, workspace.OwnDir{Name: "state", Path: p})
		}
	}
	if p, err := d.e.DataDir(); err == nil {
		out = append(out, workspace.OwnDir{Name: "data", Path: p})
	}
	return out
}
