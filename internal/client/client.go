package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/server/rpc/msgpackrpc"

	"github.com/yongjohnlee80/autodoc/internal/endpoint"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// spawnProbeWindow bounds how long Connect keeps dialing after the first refusal, a daemon it
// spawned included.
const spawnProbeWindow = 15 * time.Second

// ConnectError is a daemon that did not answer within the probe window.
type ConnectError struct {
	Addr    string        // the socket dialed
	Window  time.Duration // how long it was dialed for
	LogPath string        // the spawned daemon's log; "" when none was spawned
	Last    error         // the last dial's error
}

func (e *ConnectError) Error() string {
	msg := fmt.Sprintf("connect %s: the daemon did not answer within %s (last: %v)", e.Addr, e.Window, e.Last)
	if e.LogPath != "" {
		msg += " — see " + e.LogPath
	}
	return msg
}

func (e *ConnectError) Unwrap() error { return e.Last }

// errNotConnected is a call with no connection: the session is between connections.
var errNotConnected = errors.New("not connected to the daemon")

// Session is a client's ONLY path to the core: a golib rpc client, the handshake, and the
// connection's generation. Every result the host applies was asked under a generation; a
// reconnect moves it on, so an answer from an old connection is never applied.
type Session struct {
	// name is what the hello says: rpc.TUIName (the default), held to this build's protocol, or
	// another client's (As), admitted across the daemon's range
	name   string
	info   map[string]any // the hello's other keys (WithInfo)
	addr   string
	spawn  func() (logPath string, err error) // start `autodoc --serve`; nil: never
	window time.Duration
	// resolve, when set, finds the address afresh at each Connect (internal/endpoint): the store's
	// daemon may serve on another config's socket. configured is where a spawned daemon binds, so
	// a Connect that spawns dials it from then on.
	resolve    func(ctx context.Context) string
	configured string
	// find, when set, names the daemon at each Connect, in place of an address and a spawn
	// (UseFinder): the session resolves no socket and starts no daemon of its own
	find func(ctx context.Context) (Found, error)
	// noOlder holds the session to this build's protocol, whatever its name (NoOlder)
	noOlder bool
	// storePath, when set, is the store this session must find served: a daemon that answers with
	// another store's id is refused (StoreMismatchError)
	storePath string
	// pgSchema, when set, is the schema of the store on PostgreSQL this session must find served:
	// the daemon on the configured socket must say that engine and schema (ForPaths)
	pgSchema string
	// stateDir, when set, is where restart handoffs are kept (handoff.go); self is this process;
	// handoffCap bounds how long one Connect waits on handoffs in all, on its own clock
	stateDir   string
	self       int64
	handoffCap time.Duration
	// beforeCall, when set (tests only), runs on the worker before each call: the seam that holds
	// one answer back while a later one lands
	beforeCall func(method string, params []any)
	// afterCall, when set (tests only), runs on the worker after each call, before its answer is
	// handed back: the seam that holds an answer already read while the page moves on
	afterCall func(method string)
	// failCall, when set (tests only), answers a call with its error instead of sending it: the
	// seam for a daemon that refuses one verb
	failCall func(method string) error
	// apart are the verbs sent on the polling connection (Apart, apart.go); read without mu
	apart map[string]bool

	mu      sync.Mutex
	client  *golibrpc.Client
	gen     uint64
	version string
	pid     int64        // the daemon's process, as its hello said
	stale   *OlderServer // the daemon refused this build's protocol, and is older: what it said
	token   string       // this connection's client token, as its hello said (events.go)
	head    int64        // the event log's head when this connection said hello
	storeID string       // the store the daemon serves, as its hello said
	// instance is the daemon's run, and proto the protocol the primary was admitted at, as its
	// hello said: what the polling connection's hello must say too
	instance string
	proto    int64
	// poll is the polling connection (apart.go), dialed under primary generation pollGen;
	// pollDialing closes when the dial of one in flight ends, nil when none is
	poll        *golibrpc.Client
	pollGen     uint64
	pollDialing chan struct{}
}

// OlderServer is a daemon of an older protocol than this build's, as its probe said: a restart
// stops it and starts the installed autodoc.
type OlderServer struct {
	Protocol int64
	Version  string
	PID      int64
	// Instance is the run that refused, as its probe said: what a restart names. "" for a daemon
	// that says none, which no restart can name.
	Instance string
}

// MismatchError is a daemon speaking another protocol than this build's.
type MismatchError struct {
	Client, Server int64
	Version        string // the daemon's
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("protocol mismatch: this TUI speaks %d, the backend (autodoc %s) %d", e.Client, e.Version, e.Server)
}

// StoreMismatchError is a daemon answering on the session's socket for another store than the
// config names (endpoint.CheckStore).
type StoreMismatchError = endpoint.StoreMismatchError

// NewSession is the session to the daemon on the unix socket addr. spawn, when not nil, starts the
// daemon once when nothing answers.
func NewSession(addr string, spawn func() (string, error)) *Session {
	return &Session{name: rpc.TUIName, addr: addr, spawn: spawn, window: spawnProbeWindow, self: int64(os.Getpid()), handoffCap: handoffSpan}
}

// As has the session say hello as name. Any name but rpc.TUIName is admitted across the daemon's
// protocol range: a daemon older than this build is spoken to at its own protocol, when this build
// still serves it (rpc.MinProtocol), so a client that is not the TUI survives a protocol apart.
func (s *Session) As(name string) *Session {
	s.name = name
	return s
}

// Found is a daemon as something outside the session found it: where it answers, and what its own
// hello said it serves and which run it is. A session with a finder takes a connection only when
// the hello on that connection says the same.
type Found struct{ Address, StoreID, Engine, Schema, Instance string }

// is reports whether hello, a sys.hello's answer, is the daemon f names: the same run, serving the
// same store (and on PostgreSQL the same engine and schema; both are empty for a SQLite store, on
// either side). An empty instance matches nothing: a daemon that cannot be told from another is
// not the one that was found.
func (f Found) is(hello map[string]any) bool {
	instance, _ := hello["instance"].(string)
	storeID, _ := hello["store_id"].(string)
	engine, _ := hello["engine"].(string)
	schema, _ := hello["schema"].(string)
	return f.Instance != "" && instance == f.Instance && storeID == f.StoreID && engine == f.Engine && schema == f.Schema
}

// UseFinder has find name the daemon at each Connect, in place of an address and a spawn: a
// program that runs on another program's daemon asks that program where it is, and never starts,
// resolves or restarts one by rules of its own. Connect then takes only the daemon find named
// (connectFound). Such a session starts no daemon (CanSpawn is false) and keeps no handoffs,
// whatever spawn or state directory it was given.
func (s *Session) UseFinder(find func(ctx context.Context) (Found, error)) *Session {
	s.find = find
	return s
}

// NoOlder holds the session to this build's protocol, whatever its name. A daemon that refuses it
// is a *MismatchError, an older one kept as Stale(), as for rpc.TUIName: the hello is never said
// again at the daemon's protocol, which would give a program written against this build's verbs a
// session that lacks some of them. A daemon that admits it is used, a newer one included: the
// check of server_protocol stays rpc.TUIName's alone.
func (s *Session) NoOlder() *Session {
	s.noOlder = true
	return s
}

// WithInfo adds info to the session's hello beside its protocol and name: who the client is (the
// CLI's agent, cwd and pid), which the daemon puts in the client's token, so its events say who
// made them. A daemon that does not read a key ignores it.
func (s *Session) WithInfo(info map[string]any) *Session {
	s.info = info
	return s
}

// helloInfo is the hello's map at proto: the session's info, then its protocol and name.
func (s *Session) helloInfo(proto int64) map[string]any {
	m := map[string]any{}
	for k, v := range s.info {
		m[k] = v
	}
	m["protocol"], m["name"] = proto, s.name
	return m
}

// address is where the session dials now.
func (s *Session) address() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

func (s *Session) setAddr(addr string) {
	s.mu.Lock()
	s.addr = addr
	s.mu.Unlock()
}

// UseResolver has each Connect find its address with resolve first, and dial configured, where a
// spawned daemon binds, once it spawns one: a daemon found on another socket that is gone by the
// time it is dialed costs one spawn here, never a dial loop on a dead address.
func (s *Session) UseResolver(configured string, resolve func(ctx context.Context) string) *Session {
	s.configured, s.resolve = configured, resolve
	return s
}

// ForStore has each Connect find the daemon serving the store at storePath (internal/endpoint):
// the configured socket, or another config's, when that daemon's lease-info names it and it answers
// as this store's daemon.
func (s *Session) ForStore(configured, storePath string) *Session {
	s.storePath = storePath
	return s.UseResolver(configured, func(ctx context.Context) string { return endpoint.Holder(ctx, storePath, configured) })
}

// ForPaths is ForStore for the store p names: a SQLite file's, or a store on PostgreSQL, whose
// daemon is the one on the configured socket, matched by the engine and schema its hello says
// (docs/decisions/store.md#the-daemon-on-postgresql).
func (s *Session) ForPaths(p endpoint.Paths) *Session {
	if p.Postgres() {
		s.pgSchema = p.Schema
		return s.UseResolver(p.Socket, func(context.Context) string { return p.Socket })
	}
	return s.ForStore(p.Socket, p.Store)
}

// checkStore refuses a daemon that serves another store than the session's (ForStore, ForPaths).
func (s *Session) checkStore(hello map[string]any) error {
	if s.pgSchema != "" {
		engine, _ := hello["engine"].(string)
		schema, _ := hello["schema"].(string)
		return endpoint.CheckPostgresStore(s.address(), s.pgSchema, engine, schema)
	}
	if s.storePath == "" {
		return nil
	}
	served, _ := hello["store_id"].(string)
	protocol, _ := hello["server_protocol"].(int64) // absent before protocol 13, with store_id
	return endpoint.CheckStore(s.address(), s.storePath, served, protocol)
}

// UseHandoffs keeps restart handoffs in stateDir, the daemon's state directory: Connect waits on
// another process's restart before it spawns, and WriteHandoff announces this one's (handoff.go).
func (s *Session) UseHandoffs(stateDir string) *Session {
	s.stateDir = stateDir
	return s
}

// keepsHandoffs is whether this session reads and writes restart handoffs: with a finder they are
// the finder's program's, whatever UseHandoffs was told.
func (s *Session) keepsHandoffs() bool { return s.stateDir != "" && s.find == nil }

// WriteHandoff announces that this process is restarting the daemon: until the handoff's deadline,
// another client's Connect only dials, so the daemon this one spawns is the one that serves. A
// session without a state directory writes none.
func (s *Session) WriteHandoff() error {
	if !s.keepsHandoffs() {
		return nil
	}
	return writeHandoff(s.stateDir, s.address(), s.self, time.Now())
}

// RemoveHandoff removes this process's handoff, once its daemon answers or its restart failed.
func (s *Session) RemoveHandoff() {
	if s.keepsHandoffs() {
		removeHandoff(s.stateDir, s.address(), s.self)
	}
}

// heldBack reports whether a restart another process announced holds this Connect back from
// spawning: a live handoff, while this Connect has waited on handoffs for less than handoffCap in
// all, on its own monotonic clock, from the first it saw (since: zero until then). Past the cap
// every handoff counts as lapsed, so a deadline stretched by a clock step, a reused pid or one
// handoff after another never holds a Connect for longer.
func (s *Session) heldBack(since time.Time) bool {
	if !s.keepsHandoffs() || !since.IsZero() && time.Since(since) >= s.handoffCap {
		return false
	}
	h, ok := readHandoff(s.stateDir, s.address())
	return ok && h.holdsBack(s.self, s.address(), time.Now())
}

// Connect dials the daemon: on refusal it spawns --serve (once, when it may) and retries with
// backoff, 100 ms doubling to 2 s, within the probe window; then it says hello at this build's
// protocol. The generation moves as soon as Connect begins. While another process's restart
// handoff stands (heldBack), it only dials, the probe window suspended, and connects as soon as
// that restart's daemon answers; once the handoff ends, dies, lapses or reaches this Connect's
// cap, a full window starts, with the spawn allowed. ctx ends it at any point, and so does a socket
// another user's process listens on (ipc.ErrOtherUser), and a process that may open no connection
// (ipc.ErrNotAllowed), at once.
func (s *Session) Connect(ctx context.Context) error {
	s.mu.Lock()
	old, oldPoll := s.client, s.takePoll()
	s.client = nil
	s.gen++
	s.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	if oldPoll != nil {
		_ = oldPoll.Close()
	}
	if s.find != nil {
		return s.connectFound(ctx)
	}
	if s.resolve != nil {
		s.setAddr(s.resolve(ctx))
	}
	backoff := 100 * time.Millisecond
	spawned, logPath := false, ""
	var deadline, heldSince time.Time
	held := false
	var cli *golibrpc.Client
	for {
		var err error
		cli, err = s.dial(ctx)
		if err == nil {
			break
		}
		if errors.Is(err, ipc.ErrOtherUser) {
			return err // another user's process holds the socket: no wait or spawn makes it this user's
		}
		if errors.Is(err, ipc.ErrNotAllowed) {
			return err // a daemon may well run: this process can't reach it, and none it starts either
		}
		switch {
		case s.heldBack(heldSince):
			if heldSince.IsZero() {
				heldSince = time.Now()
			}
			held, deadline = true, time.Time{} // the window waits for the restart
		case held:
			held, backoff = false, 100*time.Millisecond // the handoff ended: dial again at once
		}
		if !held && deadline.IsZero() {
			deadline = time.Now().Add(s.window)
		}
		if !held && s.spawn != nil && !spawned {
			if logPath, err = s.spawn(); err != nil {
				return fmt.Errorf("starting autodoc --serve: %w", err)
			}
			spawned = true
			if s.configured != "" {
				s.setAddr(s.configured) // the daemon just started binds the configured socket
			}
		}
		if !held && time.Now().After(deadline) {
			return &ConnectError{Addr: s.address(), Window: s.window, LogPath: logPath, Last: err}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
			// NOTE: the daemon is another process starting, and nothing tells this one when its socket
			// accepts: connecting is tried again, the wait doubling to 2 s, bounded by the window and ctx.
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 2*time.Second)
	}
	cli, m, err := s.hello(ctx, cli)
	if err != nil {
		return err
	}
	if err := s.checkStore(m); err != nil {
		_ = cli.Close()
		return err
	}
	s.adopt(cli, m)
	return nil
}

// adopt makes cli the session's connection, with what its hello said.
func (s *Session) adopt(cli *golibrpc.Client, m map[string]any) {
	v, _ := m["version"].(string)
	pid, _ := m["pid"].(int64)
	token, _ := m["client"].(string)
	head, _ := m["events"].(int64)
	storeID, _ := m["store_id"].(string)
	instance, _ := m["instance"].(string)
	proto, _ := m["protocol"].(int64)
	s.mu.Lock()
	s.client, s.version, s.pid, s.stale, s.token, s.head, s.storeID = cli, v, pid, nil, token, head, storeID
	s.instance, s.proto = instance, proto
	s.mu.Unlock()
}

// errNotTheDaemonFound is a daemon that answered where the finder pointed and is not the one it
// named: another took its place between the find and the hello. The next find names what is there.
var errNotTheDaemonFound = errors.New("the daemon that answered is not the one that was found")

// connectFound is Connect for a session with a finder. Each round asks the finder for the daemon,
// dials it, and says hello at this build's protocol; the connection is taken only when that hello
// names the daemon found (Found.is). ONE deadline, from here, bounds every find, dial, hello, probe
// and wait between rounds: a run of dials that succeed and hellos from a daemon that is not the one
// found spends it as failed dials do, and ends as a *ConnectError. The older daemon an earlier
// Connect kept (Stale) is dropped first: it is not this Connect's.
//
// A hello refused for its protocol names no daemon, so the daemon is probed on a connection of its
// own. Only when the probe reaches the very run that was found is that a mismatch, with an older
// one kept as Stale, the run a restart may name. A probe that reaches another daemon keeps
// nothing: the next round finds it, and it may admit this build. The hello is never said again at
// the daemon's protocol (NoOlder's rule, which a session with a finder always keeps).
//
// The finder's own error ends Connect with it, whole: it is the other program's word for why no
// daemon can be had. So does a socket another user's process listens on, at once. Every
// connection that is not taken is closed.
func (s *Session) connectFound(parent context.Context) error {
	s.mu.Lock()
	s.stale = nil
	s.mu.Unlock()
	ctx, cancel := context.WithDeadline(parent, time.Now().Add(s.window))
	defer cancel()
	backoff := 100 * time.Millisecond
	// last is why the latest whole round gave no session. A step the deadline cut short says only
	// that time ran out, so it stands as the reason only when no round came before it.
	var last error
	deadline, _ := ctx.Deadline()
	over := func() bool { return ctx.Err() != nil || !time.Now().Before(deadline) }
	note := func(err error) {
		if last == nil || !over() {
			last = err
		}
	}
	for {
		f, err := s.find(ctx)
		if err != nil {
			if over() {
				note(err)
				return s.foundEnded(ctx, parent, last)
			}
			return err
		}
		s.setAddr(f.Address)
		cli, err := s.dial(ctx)
		switch {
		case errors.Is(err, ipc.ErrOtherUser):
			return err // another user's process holds the socket: no wait makes it this user's
		case errors.Is(err, ipc.ErrNotAllowed):
			return err // this process may connect to none: no wait changes that
		case err != nil:
			note(err)
		default:
			taken, again, err := s.helloFound(ctx, cli, f)
			var mismatch *MismatchError
			switch {
			case taken:
				return nil
			case err != nil && !errors.As(err, &mismatch) && over():
				note(err) // the deadline cut the hello short: the connect's end, not the daemon's answer
				return s.foundEnded(ctx, parent, last)
			case err != nil:
				return err
			}
			note(again)
		}
		select {
		case <-ctx.Done():
			return s.foundEnded(ctx, parent, last)
			// NOTE: the daemon is another process, started or replaced by a third: nothing tells this
			// one when the daemon found answers, so the find is asked again, the wait doubling to
			// 2 s, bounded by the one deadline.
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 2*time.Second)
	}
}

// foundEnded is how connectFound ends with its context done: the caller's own cancellation as it
// is, and the session's deadline as a *ConnectError with the last step's error.
func (s *Session) foundEnded(ctx, parent context.Context, last error) error {
	<-ctx.Done() // a step can see the deadline pass a moment before the context does
	if err := parent.Err(); err != nil {
		return err
	}
	return &ConnectError{Addr: s.address(), Window: s.window, Last: last}
}

// helloFound says hello on cli, a connection to where f was found. taken: the hello named f, and
// cli is the session's. err: Connect ends with it (a mismatch, or a hello that failed otherwise).
// Neither: again is why this round gave no session, and the next round finds the daemon again.
// cli is closed unless it was taken.
func (s *Session) helloFound(ctx context.Context, cli *golibrpc.Client, f Found) (taken bool, again, err error) {
	res, herr := cli.Call(ctx, "sys.hello", s.helloInfo(rpc.Protocol))
	m, _ := res.(map[string]any)
	var re *golibrpc.Error
	switch {
	case herr == nil && f.is(m):
		s.adopt(cli, m)
		return true, nil, nil
	case herr == nil:
		_ = cli.Close()
		return false, errNotTheDaemonFound, nil
	case errors.As(herr, &re) && re.Code == rpc.CodeProtocolMismatch:
		_ = cli.Close() // a refused hello spends its connection: the probe is a new one
		info, perr := s.probe(ctx)
		switch {
		case errors.Is(perr, ipc.ErrOtherUser):
			return false, nil, perr // as for the first dial: no wait makes the socket this user's
		case perr != nil:
			return false, fmt.Errorf("hello: protocol mismatch, and the probe failed: %w", perr), nil
		case info.Instance != "" && info.Instance == f.Instance:
			if info.Protocol < rpc.Protocol {
				s.mu.Lock()
				s.stale = &info
				s.mu.Unlock()
			}
			return false, nil, &MismatchError{Client: rpc.Protocol, Server: info.Protocol, Version: info.Version}
		case info.Instance == "" && f.Instance == "":
			// a daemon too old to say its run: refused by its versions, with nothing kept as stale,
			// so no restart of it can be offered
			return false, nil, &MismatchError{Client: rpc.Protocol, Server: info.Protocol, Version: info.Version}
		}
		return false, errNotTheDaemonFound, nil // another daemon answers by now: it may admit this build
	}
	_ = cli.Close()
	return false, nil, fmt.Errorf("hello: %w", herr)
}

// hello says hello on cli at this build's protocol, and answers with the connection that was
// admitted and its reply; it closes cli when it fails. The TUI is held to this build's protocol: a
// daemon that refuses it, or admits it at another, is a mismatch (and an older one is kept as
// Stale). A session that asked to be held to it (NoOlder) gets the same mismatch from a daemon
// that refuses it. Any other client, refused by an older daemon this build still serves, says
// hello again at that daemon's protocol, on a new connection: a refused hello spends its session
// for good.
func (s *Session) hello(ctx context.Context, cli *golibrpc.Client) (*golibrpc.Client, map[string]any, error) {
	res, err := cli.Call(ctx, "sys.hello", s.helloInfo(rpc.Protocol))
	if err != nil {
		_ = cli.Close()
		var re *golibrpc.Error
		if !errors.As(err, &re) || re.Code != rpc.CodeProtocolMismatch {
			return nil, nil, fmt.Errorf("hello: %w", err)
		}
		if s.name == rpc.TUIName || s.noOlder {
			return nil, nil, s.mismatch(ctx)
		}
		info, err := s.probe(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("hello: protocol mismatch, and the probe failed: %w", err)
		}
		if info.Protocol >= rpc.Protocol || info.Protocol < rpc.MinProtocol {
			return nil, nil, &MismatchError{Client: rpc.Protocol, Server: info.Protocol, Version: info.Version}
		}
		if cli, err = s.dial(ctx); err != nil {
			return nil, nil, err
		}
		if res, err = cli.Call(ctx, "sys.hello", s.helloInfo(info.Protocol)); err != nil {
			_ = cli.Close()
			return nil, nil, fmt.Errorf("hello at protocol %d: %w", info.Protocol, err)
		}
	}
	m, _ := res.(map[string]any)
	// The daemon holds the TUI to its own protocol by name; a daemon that admitted this build at
	// another one is a mismatch all the same, so the restart offer follows rather than a session
	// that half works.
	if sp, ok := m["server_protocol"].(int64); ok && sp != rpc.Protocol && s.name == rpc.TUIName {
		_ = cli.Close()
		return nil, nil, s.mismatch(ctx)
	}
	return cli, m, nil
}

// mismatch probes a daemon that refused this build's protocol: a hello declaring none is answered
// with its number, version and process. An older one is kept as Stale, for a restart.
func (s *Session) mismatch(ctx context.Context) error {
	info, err := s.probe(ctx)
	if err != nil {
		return fmt.Errorf("hello: protocol mismatch, and the probe failed: %w", err)
	}
	if info.Protocol < rpc.Protocol {
		s.mu.Lock()
		s.stale = &info
		s.mu.Unlock()
	}
	return &MismatchError{Client: rpc.Protocol, Server: info.Protocol, Version: info.Version}
}

// dial connects to the daemon's socket, refusing one another user's process listens on
// (ipc.ErrOtherUser): every connection of the session's is dialled here.
func (s *Session) dial(ctx context.Context) (*golibrpc.Client, error) {
	return golibrpc.Dial(ctx, s.address(), msgpackrpc.New(nil), golibrpc.ClientNetwork(ipc.Network), golibrpc.WithConnDialer(ipc.RPCDialer))
}

func (s *Session) probe(ctx context.Context) (OlderServer, error) {
	cli, err := s.dial(ctx)
	if err != nil {
		return OlderServer{}, err
	}
	defer cli.Close()
	res, err := cli.Call(ctx, "sys.hello", map[string]any{"name": s.name})
	if err != nil {
		return OlderServer{}, err
	}
	m, _ := res.(map[string]any)
	var info OlderServer
	info.Protocol, _ = m["protocol"].(int64)
	info.Version, _ = m["version"].(string)
	info.PID, _ = m["pid"].(int64)
	info.Instance, _ = m["instance"].(string)
	return info, nil
}

// ForgetStale drops the older daemon once it has stopped: a retry then starts the installed one.
func (s *Session) ForgetStale() {
	s.mu.Lock()
	s.stale = nil
	s.mu.Unlock()
}

// Stale is the older daemon this build's hello was refused by; nil when there is none.
func (s *Session) Stale() *OlderServer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stale
}

// ErrInstanceChanged is a stop refused: the daemon reached is not the run that was named. Nothing
// was asked of it.
var ErrInstanceChanged = errors.New("client: the backend is another than the one asked about")

// StopInstance says hello on cli at protocol, as name, and sends sys.shutdown on that same
// connection only when that hello names instance: a connection reaches one daemon for its whole
// life, so the run its hello names is the run the shutdown reaches. It is the one place a shutdown
// follows a hello (Session.StopStale's, and the restart helper's). An empty instance stops
// nothing. A hello refused for its protocol is another daemon too: the run that was named admitted
// that protocol.
func StopInstance(ctx context.Context, cli *golibrpc.Client, protocol int64, name, instance string) error {
	if instance == "" {
		return ErrInstanceChanged
	}
	res, err := cli.Call(ctx, "sys.hello", map[string]any{"protocol": protocol, "name": name})
	if err != nil {
		var re *golibrpc.Error
		if errors.As(err, &re) && re.Code == rpc.CodeProtocolMismatch {
			return fmt.Errorf("%w: it refuses protocol %d", ErrInstanceChanged, protocol)
		}
		return fmt.Errorf("hello at protocol %d: %w", protocol, err)
	}
	m, _ := res.(map[string]any)
	if got, _ := m["instance"].(string); got != instance {
		return ErrInstanceChanged
	}
	_, err = cli.Call(ctx, "sys.shutdown")
	return err
}

// StopStale stops the older daemon while it is still the run instance: a connection declaring its
// protocol, for sys.hello and sys.shutdown alone (frozen across protocols), the second sent only
// when the first names instance (StopInstance).
func (s *Session) StopStale(ctx context.Context, instance string) error {
	old := s.Stale()
	if old == nil {
		return errors.New("tui: no older backend to stop")
	}
	cli, err := s.dial(ctx)
	if err != nil {
		return err
	}
	defer cli.Close()
	return StopInstance(ctx, cli, old.Protocol, rpc.TUIName, instance)
}

// Shutdown stops the connected daemon while the session is at generation gen and its daemon is the
// run instance; otherwise ErrInstanceChanged, and nothing is sent.
func (s *Session) Shutdown(ctx context.Context, gen uint64, instance string) error {
	s.mu.Lock()
	cli, same := s.client, s.gen == gen && s.instance == instance && instance != ""
	s.mu.Unlock()
	if cli == nil || !same {
		return ErrInstanceChanged
	}
	// On the client taken with the check, under the one lock: a session that connects to another
	// daemon afterwards sends that daemon nothing. A client closed since fails the call.
	_, err := cli.Call(ctx, "sys.shutdown")
	return err
}

// Call calls method on the connection there is now: a verb kept apart (Apart) on the polling
// connection, every other on the primary.
func (s *Session) Call(ctx context.Context, method string, params ...any) (any, error) {
	s.mu.Lock()
	cli := s.client
	s.mu.Unlock()
	if cli == nil {
		return nil, errNotConnected
	}
	return s.callOn(ctx, cli, s.apart[method], method, params...)
}

// ErrGenerationMoved is a call not made: the session is no longer at the generation it was for.
var ErrGenerationMoved = errors.New("client: the session has connected again since")

// CallAt is Call on the connection of generation gen, or nothing: the client is taken with the
// check, under the session's one lock, and the call is made on that client. A worker that runs
// after a reconnect sends the replacement nothing. It is always the primary's: the polling
// connection (Apart) is dialed for the generation there is, not for gen.
func (s *Session) CallAt(ctx context.Context, gen uint64, method string, params ...any) (any, error) {
	s.mu.Lock()
	cli, same := s.client, s.gen == gen
	s.mu.Unlock()
	switch {
	case !same:
		return nil, ErrGenerationMoved
	case cli == nil:
		return nil, errNotConnected
	}
	return s.callOn(ctx, cli, false, method, params...)
}

// ErrOtherStore is a call not made: the daemon that answers serves another store than the one it was for.
var ErrOtherStore = errors.New("client: the daemon serves another store")

// CallStore is Call on a daemon that serves store, or nothing: the client is taken with the check, under
// the session's one lock, and the call is made on that client. It is always the primary's.
func (s *Session) CallStore(ctx context.Context, store, method string, params ...any) (any, error) {
	s.mu.Lock()
	cli, same := s.client, s.storeID == store
	s.mu.Unlock()
	switch {
	case cli == nil:
		return nil, errNotConnected
	case !same:
		return nil, ErrOtherStore
	}
	return s.callOn(ctx, cli, false, method, params...)
}

// callOn makes a call on cli, or on the polling connection when apart, between the tests' seams.
func (s *Session) callOn(ctx context.Context, cli *golibrpc.Client, apart bool, method string, params ...any) (any, error) {
	if s.beforeCall != nil {
		s.beforeCall(method, params)
	}
	if s.failCall != nil {
		if err := s.failCall(method); err != nil {
			return nil, err
		}
	}
	var res any
	var err error
	if apart {
		res, err = s.callApart(ctx, method, params...)
	} else {
		res, err = cli.Call(ctx, method, params...)
	}
	if s.afterCall != nil {
		s.afterCall(method)
	}
	return res, err
}

// Gen is the connection's generation.
func (s *Session) Gen() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen
}

// PID is the daemon's process, as its hello said; 0 before one answered.
func (s *Session) PID() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pid
}

// Instance is the connected daemon's run, as its hello said; "" with no connection.
func (s *Session) Instance() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		return ""
	}
	return s.instance
}

// CanSpawn is whether this session starts a daemon when none answers: what a restart needs to
// bring one back.
func (s *Session) CanSpawn() bool { return s.spawn != nil && s.find == nil }

// Client is this connection's client token, as its hello said: the events this TUI caused carry it.
func (s *Session) Client() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

// StoreID is the store the daemon serves, as its hello said ("" before protocol 13): what a crew
// session context names, so a CLI using it reaches the same store.
func (s *Session) StoreID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.storeID
}

// Protocol is what the daemon answers this session in, as its hello said: an older daemon's own.
func (s *Session) Protocol() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.proto
}

// EventsHead is the event log's head when this connection said hello: where following it begins.
func (s *Session) EventsHead() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.head
}

// Version is the daemon's, as its hello said.
// Address is where the session dials now: the address a Connect resolved, or the configured one
// after a spawn.
func (s *Session) Address() string { return s.address() }

func (s *Session) Version() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.version
}

// Done is closed when the connection ends; nil (never ready) with none.
func (s *Session) Done() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		return nil
	}
	return s.client.Done()
}

// Close ends the connection, and the polling connection with it.
func (s *Session) Close() {
	s.mu.Lock()
	cli, poll := s.client, s.takePoll()
	s.client = nil
	s.gen++
	s.mu.Unlock()
	if cli != nil {
		_ = cli.Close()
	}
	if poll != nil {
		_ = poll.Close()
	}
}
