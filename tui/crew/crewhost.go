package crew

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/internal/userperm"
	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	corecrew "github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE WINDOW'S CREW IDENTITY (docs/decisions/crew.md#scopes-and-fenced-ownership).
//
// An AutoDoc window hosts its agents under one scope, autodoc:<id>, which it claims from the daemon
// with a run token: random, made once per process, and kept in memory only. Holding the token is
// what lets this process reattach after a reconnect; another window, or this one's crash successor,
// can read the scope list but never reattach. The scope ids, not secrets, are kept in
// <agentDir>/.crew-scopes/, so a successor claims a crashed window's scope back once its lease has
// lapsed, before it would make a new one.

// crewRenewEvery is how often the window renews its scope's lease, a third of the daemon's 90 s.
const crewRenewEvery = 30 * time.Second

// crewReleaseWait bounds the release a clean quit sends: the program is stopping, and a daemon that
// doesn't answer must not hold it.
const crewReleaseWait = 2 * time.Second

// crewCore is what the window's crew identity needs of the program.
type crewCore interface {
	Call(ctx context.Context, verb string, params ...any) (any, error)
	Go(fn func(context.Context) any, then func(any))
	After(d time.Duration, fn func())
	Notify(msg string)
	Tr(id string) string
	Trf(id string, args ...any) string
	// DaemonAddress and StoreID are the daemon a session context names: its socket and its store
	DaemonAddress() string
	StoreID() string
	AskWhenFree(q feature.Question)
}

// sessionScoped is a core whose agents live in a session's own process (docs/decisions/sessions.md):
// the scope is the session's, which goes on when this window quits or another takes it. Its agents'
// sessions and credentials are then not this window's to end.
type sessionScoped interface {
	SessionScope() string
	SessionGoesOn() bool
	// SessionLost is that the session is not this holder's any more: another serves it.
	SessionLost() bool
	// SessionSays tells the user, on the loop, why a claim failed, when that is the session's own matter.
	SessionSays(err error) bool
}

// goesOn is that the agents go on without this window.
func (h *CrewHost) goesOn() bool {
	s, ok := h.c.(sessionScoped)
	return ok && s.SessionGoesOn()
}

// CrewHost holds the window's scope. Its fields are the loop's: work off it answers through Go.
type CrewHost struct {
	c   crewCore
	dir string // <agentDir>/.crew-scopes: the scope ids this machine's windows claimed, by crewFileName
	// namesWarn is what renaming an earlier build's folders could not do (crewnames.go), said at the
	// first claim
	namesWarn error
	run       string // this process's run token: in memory only, never written
	proc      string // this process's reference (corecrew.ProcRef), "" when unknown
	scope     string // the scope held, "" before the first claim
	epoch     int64
	gen       uint64 // bumped by each claim: an earlier claim's renewals stop
	claiming  bool
	// claimFailing is that the claims have failed since the last one that held: the outage was told
	// of (autodoc.crew.no_scope), once, and its retries say nothing
	claimFailing bool
	offered      bool                          // the orphans were offered this run (creworphans.go)
	offeredFor   string                        // under this scope; "" for never by this holder
	sessions     map[string]agents.CrewSession // the agents' sessions registered and not yet ended, by id
	regs         map[string]*crewRegistration  // what registered each of sessions, by id: its secret, kind and daemon, for its context
	// pending is each codename's registration whose answer was lost: the daemon may have committed
	// it, so its exact tuple is replayed, by the codename's next start or by settle, never a fresh
	// one that would find the session it left as busy. owed is each ended session whose crew.exit
	// the daemon has not confirmed, by id: asked again until it answers.
	pending map[string]*crewRegistration
	owed    map[string]crewOwedExit
	// exitWaiters is what waits on an owed exit's answer, by session id (whenExited)
	exitWaiters map[string][]func()
	// deliverJob types a fallback job's text into codename's terminal through the agents' base,
	// done hearing what came of it (crewfallback.go); nil takes no jobs
	deliverJob func(codename, text string, done func(error))
	// taken is the fallback jobs this run took, which it told the user of itself (tookJob); onClaim
	// is told each claim that held (crewInbox.recheckFallbacks)
	taken   map[string]bool
	onClaim func()
	// todos is the window's assignment feed (crewtodos.go): the tasks assigned to its agents from
	// outside the window, mailed to them
	todos *todoFeed
	// onTodoFiles is told the task files each read of the feed found moved, rewritten or removed
	// (todomove.go: the open buffers on them follow); nil tells no one
	onTodoFiles func([]TodoFileChange)
}

// crewRegistration is one registration's tuple, everything crew.register is sent: a replay sends it
// as it was, which the daemon answers with the session it committed
// (docs/decisions/crew.md#sessions-and-the-guard).
type crewRegistration struct {
	codename, kind string
	prompts        bool             // the CLI's settings report its permission prompts (crew.register's prompts)
	via            corecrew.MailVia // how the session reads its mail, as its setup delivered (crew.register's mail_via)
	workspace      int64
	instance       string
	secret         string // until the context is written, or the registration is dropped
	scope          string
	epoch          int64
	store, socket  string // the daemon that answered it: the context names this one, never a later
	dir            string
	inflight       bool // sent, its answer not yet back
}

// crewOwedExit is a session ended here whose crew.exit the daemon has not confirmed.
type crewOwedExit struct {
	s        agents.CrewSession
	why      string
	inflight bool
}

// errNoCrewScope is a registration asked of a window that holds no scope.
var errNoCrewScope = errors.New("this window holds no crew scope")

// HostHooks are what the crew host calls into the program it serves, set once as it is made
// and never swapped after: deliverJob types a fallback job's text into an agent's terminal (nil
// takes no jobs), onClaim is told each claim of the scope that held, and onTodoFiles each read of
// the assignment feed that found task files moved, rewritten or removed (nil tells no one).
type HostHooks struct {
	DeliverJob  func(codename, text string, done func(error))
	OnClaim     func()
	OnTodoFiles func([]TodoFileChange)
}

func NewHost(c crewCore, env procenv.Env, agentDir string, hooks HostHooks) *CrewHost {
	// before anything reads the folders: an earlier build's names (crewnames.go)
	kept, migrateErr := migrateCrewNames(agents.AgentBase(env, agentDir))
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand: never fails on the platforms AutoDoc runs on
	proc, _ := corecrew.ProcRef(os.Getpid())
	h := &CrewHost{c: c, dir: scopesDir(agents.AgentBase(env, agentDir)), run: hex.EncodeToString(b), proc: proc,
		sessions: map[string]agents.CrewSession{}, regs: map[string]*crewRegistration{}, pending: map[string]*crewRegistration{}, owed: map[string]crewOwedExit{},
		deliverJob: hooks.DeliverJob, onClaim: hooks.OnClaim, onTodoFiles: hooks.OnTodoFiles}
	h.todos = &todoFeed{h: h, dir: filepath.Join(agents.AgentBase(env, agentDir), ".crew-todos"), start: time.Now()}
	if len(kept) > 0 {
		migrateErr = errors.Join(migrateErr, fmt.Errorf("%s", strings.Join(kept, ", ")))
	}
	h.namesWarn = migrateErr
	return h
}

func (*CrewHost) Name() string                         { return "crew" }
func (*CrewHost) State() map[string]any                { return map[string]any{} }
func (*CrewHost) Commands() map[string]feature.Command { return map[string]feature.Command{} }

// held is the scope this window holds and its epoch; ok is false before a claim has succeeded.
func (h *CrewHost) held() (scope string, epoch int64, ok bool) {
	return h.scope, h.epoch, h.scope != ""
}

// Connected claims the window's scope on the first connection, and reattaches on every later one:
// a new connection is a new client token, never a new owner.
func (h *CrewHost) Connected() { h.claim() }

// Kinds: a change to a todo store may be an assignment to one of the window's agents (crewtodos.go).
func (*CrewHost) Kinds() []string { return []string{"todos.changed"} }

func (h *CrewHost) Event(string, string, string) { h.todos.poll() }

// claimed is a claim's answer.
type claimed struct {
	scope string
	epoch int64
	none  bool  // the daemon has no crew (one before protocol 37): the window simply has none, said nowhere
	err   error // no scope: a daemon or store failure, shown, never a new identity minted silently
	warn  error // the scope is held, but its id could not be listed for a successor
}

func (h *CrewHost) claim() {
	if h.claiming {
		return
	}
	h.claiming = true
	held := h.scope
	h.c.Go(func(ctx context.Context) any { return h.claimOff(ctx, held) }, func(v any) {
		h.claiming = false
		r, ok := v.(claimed)
		if !ok || r.none {
			return // panicked (kept and said where it happened, feature/work.go), or a daemon with no crew
		}
		if r.err != nil {
			if !h.claimFailing { // told once an outage: the retries say nothing new
				h.claimFailing = true
				if s, ok := h.c.(sessionScoped); !ok || !s.SessionSays(r.err) {
					h.c.Notify(h.c.Trf("autodoc.crew.no_scope", r.err.Error()))
				}
			}
			h.c.After(crewRenewEvery, h.claim) // a store or daemon failure may pass: try again
			return
		}
		h.claimFailing = false
		if h.namesWarn != nil { // said once, at the first claim: the window's notices are up by then
			h.c.Notify(h.c.Trf("autodoc.crew.names_kept", h.namesWarn.Error()))
			h.namesWarn = nil
		}
		if r.warn != nil {
			h.c.Notify(h.c.Trf("autodoc.crew.scope_unlisted", r.warn.Error()))
		}
		if held != "" && r.scope != held {
			h.c.Notify(h.c.Trf("autodoc.crew.scope_lost", held, r.scope))
		}
		h.scope, h.epoch = r.scope, r.epoch
		h.gen++
		h.renewLater(h.gen)
		h.pollFallbacks(h.gen)
		h.todos.poll() // what was assigned to its agents while it was away
		if h.onClaim != nil {
			h.onClaim()
		}
		h.settle()
		h.offerOrphans()
	})
}

// claimOff reattaches held when it is set, else claims a listed scope or a new one. Off the loop.
func (h *CrewHost) claimOff(ctx context.Context, held string) claimed {
	r := h.claimAny(ctx, held)
	if feature.Code(r.err) == golibrpc.CodeMethodNotFound {
		return claimed{none: true} // the next connection, perhaps to a newer daemon, asks again
	}
	return r
}

// claimAny is claimOff's claim: held reattached, else a listed scope or a new one.
func (h *CrewHost) claimAny(ctx context.Context, held string) claimed {
	if s, ok := h.c.(sessionScoped); ok {
		epoch, err := h.claimOne(ctx, s.SessionScope())
		if err != nil {
			return claimed{err: err}
		}
		return claimed{scope: s.SessionScope(), epoch: epoch}
	}
	if held != "" {
		epoch, err := h.claimOne(ctx, held)
		if err == nil {
			return claimed{scope: held, epoch: epoch}
		}
		if feature.Code(err) != corecrew.CodeScopeBusy {
			return claimed{err: err}
		}
		// another owner holds it now (this window was away past the lease): claim one afresh
	}
	return h.claimScope(ctx)
}

// windowScopePrefix starts every scope a window claims. An assignment that carries such a scope was
// made by a window's todos panel (crewtodos.go).
const windowScopePrefix = "autodoc:"

// claimScope claims the oldest listed scope that is free, or else a new one, which it lists. A busy
// scope is another live window's; any other failure ends the claim, so a daemon or store failure
// never mints a new identity.
func (h *CrewHost) claimScope(ctx context.Context) claimed {
	for _, id := range h.listed() {
		epoch, err := h.claimOne(ctx, id)
		switch {
		case err == nil:
			return claimed{scope: id, epoch: epoch}
		case feature.Code(err) == corecrew.CodeScopeBusy:
			continue
		default:
			return claimed{err: err}
		}
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := windowScopePrefix + hex.EncodeToString(b)
	epoch, err := h.claimOne(ctx, id)
	if err != nil {
		return claimed{err: err} // a lost answer is retried by the next connection with a new id: unused ids cost nothing
	}
	r := claimed{scope: id, epoch: epoch}
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		r.warn = err
	} else if err := agents.WritePrivate(filepath.Join(h.dir, agents.CrewFileName(id)), nil); err != nil {
		r.warn = err
	}
	return r
}

func (h *CrewHost) claimOne(ctx context.Context, scope string) (int64, error) {
	v, err := h.c.Call(ctx, "crew.claim", scope, h.run, h.proc)
	if err != nil {
		return 0, err
	}
	m, _ := v.(map[string]any)
	return feature.Num(m, "epoch"), nil
}

// listed is ListedScopes of the window's folder.
func (h *CrewHost) listed() []string { return listedIn(h.dir) }

// scopesDir is where the scopes that windows and sessions claimed are listed, under the agents' folder.
func scopesDir(agentBase string) string { return filepath.Join(agentBase, ".crew-scopes") }

// ListedScopes are the scopes listed under agentBase (agents.AgentBase), the oldest first: a session's
// process claims one of them, as a window does.
func ListedScopes(agentBase string) []string { return listedIn(scopesDir(agentBase)) }

// ListScope lists scope, so that a later window or session has it once it is free, with its agents'
// folders. One that is listed keeps its age.
func ListScope(agentBase, scope string) error {
	dir := scopesDir(agentBase)
	if slices.Contains(listedIn(dir), scope) {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return agents.WritePrivate(filepath.Join(dir, agents.CrewFileName(scope)), nil)
}

// listedIn is the scope ids in dir, oldest first: a crashed window's scope comes back before a newer one's.
func listedIn(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type listedScope struct {
		id  string
		mod time.Time
	}
	var out []listedScope
	for _, e := range entries {
		// a name is crewFileName's; one that decodes to no window scope is not a claim
		id, err := agents.ParseCrewFileName(e.Name())
		if err != nil || !e.Type().IsRegular() || !strings.HasPrefix(id, windowScopePrefix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, listedScope{id, info.ModTime()})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].mod.Before(out[j].mod) })
	ids := make([]string, len(out))
	for i, s := range out {
		ids[i] = s.id
	}
	return ids
}

// renewLater renews the scope's lease crewRenewEvery from now, while claim gen is the current one.
// A renewal refused for a stale epoch means another owner took the scope: the window claims again.
// Any other failure waits for the next renewal, or the reconnect that reattaches.
func (h *CrewHost) renewLater(gen uint64) {
	h.c.After(crewRenewEvery, func() {
		if gen != h.gen || h.scope == "" {
			return
		}
		scope, epoch := h.scope, h.epoch
		h.c.Go(func(ctx context.Context) any {
			_, err := h.c.Call(ctx, "crew.renew", scope, h.run, epoch)
			return err
		}, func(v any) {
			if gen != h.gen {
				return
			}
			if err, _ := v.(error); err != nil && feature.Code(err) == corecrew.CodeStaleEpoch {
				h.claim()
				return
			}
			h.settle() // the daemon answers again: what the window owes it is asked again
			h.renewLater(gen)
		})
	})
}

// Stopped releases the scope on a clean quit, so the run can't reattach and its agents' sessions end.
// The loop has ended, so nothing is shown: a release that fails leaves the lease to lapse in 90 s.
// The release ends every session, so no registration or exit is owed any longer.
func (h *CrewHost) Stopped() {
	scope, epoch, ok := h.held()
	if !ok || h.goesOn() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), crewReleaseWait)
	defer cancel()
	_, _ = h.c.Call(ctx, "crew.release", scope, h.run, epoch)
	h.scope = ""
	for id, s := range h.sessions { // released: every session has ended, and its credential with it
		_ = corecrew.RemoveContext(s.Dir, s.ID)
		delete(h.sessions, id)
		delete(h.regs, id)
	}
	clear(h.pending)
	clear(h.owed)
}

var (
	// errCrewStale is a registration answered once the window no longer held its scope and epoch,
	// or was connected to another daemon or store: its session is ended, never started.
	errCrewStale = errors.New("the window's crew scope or daemon changed while the session was registered")
	// errCrewResolving is a start while the codename's lost registration is being asked again.
	errCrewResolving = errors.New("its last registration's answer was lost and is being asked again; start it again in a moment")
)

// crewRefused reports whether err is the daemon's definite refusal of a crew verb: nothing took
// effect, and sending it again changes nothing. Any other failure (a lost connection, a timeout, a
// store failure) may have committed, or may pass, so the verb stays owed.
func crewRefused(err error) bool {
	switch feature.Code(err) {
	case corecrew.CodeScopeBusy, corecrew.CodeStaleEpoch, corecrew.CodeCodenameBusy, corecrew.CodeInstanceReused, corecrew.CodeBadCredential,
		golibrpc.CodeMethodNotFound, golibrpc.CodeInvalidParams:
		return true
	}
	return false
}

func newSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// register starts codename's session under the window's scope
// (docs/decisions/crew.md#sessions-and-the-guard, docs/decisions/crew.md#the-session-context), off
// the loop; then is told on it. Nothing is written here: the caller, once it knows the session is
// still wanted, publishes its context and starts its process, or ends it. A registration whose
// answer was lost is kept, since the daemon may have committed it, and replayed as it was by the
// codename's next start (or by settle, which ends it); one the daemon refused is dropped. A lost
// one with other arguments (its profile edited since) is ended first. workspace is the workspace's
// id in the store; instance the host's spawn id.
func (h *CrewHost) register(codename, kind string, prompts bool, via corecrew.MailVia, workspace int64, instance, dir string, then func(agents.CrewSession, error)) {
	scope, epoch, ok := h.held()
	if !ok {
		then(agents.CrewSession{}, errNoCrewScope)
		return
	}
	store, socket := h.c.StoreID(), h.c.DaemonAddress()
	r := h.pending[codename]
	if r != nil && r.inflight {
		then(agents.CrewSession{}, errCrewResolving)
		return
	}
	if r != nil && (r.scope != scope || r.epoch != epoch || r.store != store) {
		delete(h.pending, codename) // the claim that changed the epoch ended its session; another store has none
		r = nil
	}
	if r != nil && (r.kind != kind || r.prompts != prompts || r.via != via || r.workspace != workspace) {
		h.resolve(r)
		then(agents.CrewSession{}, errCrewResolving)
		return
	}
	if r == nil {
		r = &crewRegistration{codename: codename, kind: kind, prompts: prompts, via: via, workspace: workspace, instance: instance, secret: newSecret(),
			scope: scope, epoch: epoch, store: store}
		h.pending[codename] = r
	}
	r.socket, r.dir = socket, dir // a replay names the daemon that answers it
	r.inflight = true
	h.c.Go(func(ctx context.Context) any { return h.send(ctx, r) }, func(v any) {
		r.inflight = false
		then(h.registered(r, v))
	})
}

// send is r's crew.register, off the loop.
func (h *CrewHost) send(ctx context.Context, r *crewRegistration) any {
	via, err := r.via.MarshalText()
	if err != nil {
		return err
	}
	v, err := h.c.Call(ctx, "crew.register", r.scope, h.run, r.epoch, r.codename, r.kind, strconv.FormatInt(r.workspace, 10), r.instance, r.secret, r.prompts, string(via))
	if err != nil {
		return err
	}
	m, _ := v.(map[string]any)
	return agents.CrewSession{ID: feature.Str(m, "session"), Profile: feature.Str(m, "profile"), Scope: r.scope, Epoch: r.epoch, Dir: r.dir}
}

// registered is r's answer v, on the loop: a session, now counted live, or why there is none. r
// stays pending only when the answer was lost.
func (h *CrewHost) registered(r *crewRegistration, v any) (agents.CrewSession, error) {
	s, ok := v.(agents.CrewSession)
	if !ok {
		err, _ := v.(error)
		if err == nil {
			err = errors.New("the registration did not finish")
		}
		if crewRefused(err) {
			h.forget(r)
		}
		return agents.CrewSession{}, err
	}
	h.forget(r)
	h.sessions[s.ID], h.regs[s.ID] = s, r
	return s, nil
}

func (h *CrewHost) forget(r *crewRegistration) {
	if h.pending[r.codename] == r {
		delete(h.pending, r.codename)
	}
}

// resolve ends lost registration r, which nobody is starting: replayed as it was, the session the
// daemon committed comes back and is ended (start_failed), so its codename is free.
func (h *CrewHost) resolve(r *crewRegistration) {
	if r.inflight {
		return
	}
	r.inflight = true
	h.c.Go(func(ctx context.Context) any { return h.send(ctx, r) }, func(v any) {
		r.inflight = false
		if s, err := h.registered(r, v); err == nil {
			h.exit(s, corecrew.EndedStartFailed)
		}
	})
}

// publish writes s's context file in its agent folder (private to this user, through a rename) for
// the process about to start, and answers its path, once s is still this window's: registered here
// and not ended, under the scope and epoch the window holds, on the daemon and store it was
// registered with. The context names that daemon, and its credential the registration's secret,
// which is then dropped. A session no longer the window's is refused (errCrewStale), and the caller
// ends it.
func (h *CrewHost) publish(s agents.CrewSession) (string, error) {
	r := h.regs[s.ID]
	if _, live := h.sessions[s.ID]; !live || r == nil || r.secret == "" || s.Scope != h.scope || s.Epoch != h.epoch ||
		r.store != h.c.StoreID() || r.socket != h.c.DaemonAddress() {
		return "", errCrewStale
	}
	path, err := corecrew.WriteContextWith(userperm.CreatePrivateTemp, s.Dir, corecrew.Context{Store: r.store, Socket: r.socket, Scope: s.Scope, Profile: s.Profile,
		Session: s.ID, Credential: corecrew.Credential(s.ID, r.secret), Kind: r.kind})
	r.secret = "" // kept no longer than it is needed
	return path, err
}

// exit ends s, why: its context file is removed at once on the loop, so no later process reads its
// credential; it is s's own file, so a newer session's in the folder stays. The daemon is told off
// the loop; until it answers, the exit is owed, and settle asks again.
func (h *CrewHost) exit(s agents.CrewSession, why string) {
	if h.goesOn() { // its context file is still read
		return
	}
	_ = corecrew.RemoveContext(s.Dir, s.ID)
	delete(h.sessions, s.ID)
	delete(h.regs, s.ID)
	h.owed[s.ID] = crewOwedExit{s: s, why: why}
	h.sendExit(s.ID)
}

func (h *CrewHost) sendExit(id string) {
	o, ok := h.owed[id]
	if !ok || o.inflight {
		return
	}
	o.inflight = true
	h.owed[id] = o
	h.c.Go(func(ctx context.Context) any {
		_, err := h.c.Call(ctx, "crew.exit", o.s.Scope, h.run, o.s.Epoch, o.s.ID, o.why)
		return err
	}, func(v any) {
		defer h.exitAnswered(id)
		o, ok := h.owed[id]
		if !ok {
			return
		}
		if err, _ := v.(error); v == nil || crewRefused(err) { // ended, or ended already by the scope changing hands
			delete(h.owed, id)
			return
		}
		o.inflight = false
		h.owed[id] = o
	})
}

// whenExited runs fn once the daemon has answered session id's crew.exit (now, when none is owed):
// a Restart registers its new session after the old one's exit, which would otherwise find the
// codename still taken. An exit that failed is owed still, but fn runs at its answer all the same:
// the new registration then says what is wrong, rather than waiting on settle.
func (h *CrewHost) whenExited(id string, fn func()) {
	if _, owed := h.owed[id]; !owed {
		fn()
		return
	}
	if h.exitWaiters == nil {
		h.exitWaiters = map[string][]func(){}
	}
	h.exitWaiters[id] = append(h.exitWaiters[id], fn)
}

// exitAnswered runs what waited on session id's exit.
func (h *CrewHost) exitAnswered(id string) {
	waiting := h.exitWaiters[id]
	delete(h.exitWaiters, id)
	for _, fn := range waiting {
		fn()
	}
}

// settle asks the daemon again for what the window owes it, each time it answers a renewal or a
// claim: every exit not yet confirmed, and every lost registration nobody is starting, replayed and
// ended. One under a scope or epoch the window no longer holds was ended by the claim that changed it.
func (h *CrewHost) settle() {
	for id, o := range h.owed {
		if o.s.Scope != h.scope || o.s.Epoch != h.epoch {
			delete(h.owed, id)
			continue
		}
		h.sendExit(id)
	}
	for codename, r := range h.pending {
		if r.scope != h.scope || r.epoch != h.epoch {
			if !r.inflight {
				delete(h.pending, codename)
			}
			continue
		}
		h.resolve(r)
	}
}
