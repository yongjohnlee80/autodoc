package crew

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/golib/msgpack"
	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	corecrew "github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/crew/crewtest"
	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/todo"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// crewDaemon answers a window's crew verbs with a real corecrew.Manager on the in-memory store, its
// refusals as the daemon's codes.
type crewDaemon struct {
	m       *corecrew.Manager
	mem     *crewtest.Mem // m's store
	clock   *crewtest.Clock
	failing string // a scope whose claims fail as a store failure would
	none    bool   // a daemon before crew: every crew verb is unknown
	refuse  error  // what crew.register answers instead of registering, when set
	// orphans is what crew.orphans answers; settled each crew.adopt and crew.discard, its verb then
	// its params; settleErr what they answer, when set
	orphans   []any
	settled   [][]any
	settleErr error
	// todos, when set, answers the todos verbs, in their wire form: the stores a window's assignment
	// feed reads (crewtodos_test.go)
	todos *todo.Manager
}

func newCrewDaemonForHost() *crewDaemon {
	clock := crewtest.NewClock()
	mem := crewtest.NewMem(clock.Now)
	return &crewDaemon{m: corecrew.New(mem), clock: clock, mem: mem}
}

// sessionEnded reports whether the daemon's store has session id ended.
func (d *crewDaemon) sessionEnded(t *testing.T, id string) bool {
	t.Helper()
	ended := false
	if err := d.mem.Read(context.Background(), func(tx corecrew.Tx) error {
		s, ok, err := tx.Session(id)
		ended = ok && s.Ended != nil
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return ended
}

func (d *crewDaemon) call(ctx context.Context, verb string, p ...any) (any, error) {
	if d.none {
		return nil, &golibrpc.Error{Code: golibrpc.CodeMethodNotFound, Message: "unknown method: " + verb}
	}
	if d.todos != nil && strings.HasPrefix(verb, "todos.") {
		for _, v := range d.todos.Verbs() {
			if v.Contract.Verb == verb {
				r, err := v.Call(ctx, p)
				if err != nil {
					return nil, err
				}
				return module.Wire(r)
			}
		}
	}
	if verb == "crew.claim" && d.failing != "" && p[0] == d.failing {
		return nil, errors.New("the store is unavailable")
	}
	var epoch int64
	var err error
	switch verb {
	case "crew.claim":
		epoch, err = d.m.Claim(ctx, p[0].(string), p[1].(string), p[2].(string))
	case "crew.renew":
		err = d.m.Renew(ctx, p[0].(string), p[1].(string), p[2].(int64))
	case "crew.release":
		err = d.m.Release(ctx, p[0].(string), p[1].(string), p[2].(int64))
	case "crew.register":
		if d.refuse != nil {
			return nil, d.refuse
		}
		reg, err := d.m.Register(ctx, corecrew.Registration{Scope: p[0].(string), Run: p[1].(string), Epoch: p[2].(int64),
			Codename: p[3].(string), Kind: p[4].(string), Workspace: p[5].(string), Instance: p[6].(string), Secret: p[7].(string),
			Prompts: p[8].(bool), MailVia: optString(p, 9)})
		if err != nil {
			return nil, crewWire(err)
		}
		return map[string]any{"session": reg.Session, "profile": reg.Profile}, nil
	case "crew.orphans":
		return d.orphans, nil
	case "crew.list": // as the wire decodes it: a list of objects
		entries, err := d.m.List(ctx)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(entries)
		var out []any
		err = json.Unmarshal(b, &out)
		return out, err
	case "crew.adopt", "crew.discard":
		d.settled = append(d.settled, append([]any{verb}, p...))
		return map[string]any{}, d.settleErr
	case "crew.exit":
		err = d.m.Exit(ctx, p[0].(string), p[1].(string), p[2].(int64), p[3].(string), p[4].(string))
	default:
		return nil, errors.New("no verb " + verb)
	}
	if err != nil {
		return nil, crewWire(err)
	}
	return map[string]any{"epoch": epoch}, nil
}

// crewWire is err as the daemon answers it: a crew refusal by its code, as the module maps it.
func crewWire(err error) error {
	for _, m := range []struct {
		err  error
		code int64
	}{{corecrew.ErrScopeBusy, corecrew.CodeScopeBusy}, {corecrew.ErrStaleEpoch, corecrew.CodeStaleEpoch}, {corecrew.ErrCodenameBusy, corecrew.CodeCodenameBusy},
		{corecrew.ErrInstanceReused, corecrew.CodeInstanceReused}, {corecrew.ErrBadCredential, corecrew.CodeBadCredential}} {
		if errors.Is(err, m.err) {
			return &golibrpc.Error{Code: m.code, Message: err.Error()}
		}
	}
	return err
}

// crewWindow is one window's crewCore: work runs at once, timers wait until fired, notices are kept.
type crewWindow struct {
	skipHold int  // with hold: the Go calls answered at once before the ones held
	marked   bool // Tr and Trf answer the marked test language (markedText), else the English catalog's words
	d        *crewDaemon
	timers   []func()
	notices  []string
	hold     bool     // work waits in held until release, as a call in flight does
	late     bool     // with hold, the work runs at once and only its answer waits, as a lost-then-late reply
	held     []func() // the held work's answers
	store    string   // the store the daemon serves, "store-1" when unset
	socket   string   // the daemon's address, "/run/test/d.sock" when unset
	calls    []string // the verbs called, in order
	// inboxSend, when set, answers inbox.send (the user's doorbell) instead of the daemon: the
	// messaging cells choose whether it fired (agentmessaging_test.go)
	inboxSend func(p []any) (any, error)
	// inboxForward, when set, answers inbox.forward (an assignment a peer made, sent by the daemon
	// from its maker) instead of the daemon (crewtodos_test.go)
	inboxForward func(p []any) (any, error)
	// crewList, when set, answers crew.list instead of the daemon: the messaging cells choose what
	// it says of a session's prompts
	crewList func() (any, error)
	// fallbacks and fallbackDone, when set, answer mail.fallbacks and mail.fallback_done: unset, the
	// daemon is one before protocol 42, which has neither (crewfallback_test.go)
	fallbacks, fallbackDone func(p []any) (any, error)
	card                    *feature.Asker // the question card, made at the first question
	// lost is how many of a verb's next answers are lost after the daemon committed the call, as a
	// dropped connection loses them; down how many of its next calls fail before reaching it
	lost, down map[string]int
}

func (w *crewWindow) Call(ctx context.Context, verb string, p ...any) (any, error) {
	w.calls = append(w.calls, verb)
	// the params as the real client sends them: one the wire can't carry fails here, as it does there
	if _, err := msgpack.Marshal(p); err != nil {
		return nil, fmt.Errorf("rpc: encode: %w", err)
	}
	if w.down[verb] > 0 {
		w.down[verb]--
		return nil, io.ErrUnexpectedEOF
	}
	if verb == "inbox.send" && w.inboxSend != nil {
		return w.inboxSend(p)
	}
	if verb == "inbox.forward" && w.inboxForward != nil {
		return w.inboxForward(p)
	}
	if verb == "crew.list" && w.crewList != nil {
		return w.crewList()
	}
	if hook := map[string]func([]any) (any, error){"mail.fallbacks": w.fallbacks, "mail.fallback_done": w.fallbackDone}[verb]; hook != nil {
		return hook(p)
	} else if verb == "mail.fallbacks" || verb == "mail.fallback_done" {
		return nil, &golibrpc.Error{Code: golibrpc.CodeMethodNotFound, Message: "unknown method: " + verb}
	}
	v, err := w.d.call(ctx, verb, p...)
	if err == nil && w.lost[verb] > 0 {
		w.lost[verb]--
		return nil, io.ErrUnexpectedEOF
	}
	return v, err
}
func (w *crewWindow) Go(fn func(context.Context) any, then func(any)) {
	if w.hold && w.skipHold > 0 { // answered at once: a crew start's setup before the call a cell holds
		w.skipHold--
		then(fn(context.Background()))
		return
	}
	if w.hold && w.late {
		v := fn(context.Background())
		w.held = append(w.held, func() { then(v) })
		return
	}
	if w.hold {
		w.held = append(w.held, func() { then(fn(context.Background())) })
		return
	}
	then(fn(context.Background()))
}

// release answers the held work, as its calls returning would.
func (w *crewWindow) release() {
	h := w.held
	w.held, w.hold = nil, false
	for _, f := range h {
		f()
	}
}
func (w *crewWindow) After(_ time.Duration, fn func()) { w.timers = append(w.timers, fn) }
func (w *crewWindow) Notify(msg string)                { w.notices = append(w.notices, msg) }

// AskWhenFree asks on a real question card (asker), as the window's: its replacement and its
// reentrancy are the card's own.
func (w *crewWindow) AskWhenFree(q feature.Question) {
	if w.card == nil {
		w.card = feature.NewAsker(newScripted("kb"))
	}
	w.card.AskWhenFree(q)
}
func (w *crewWindow) DaemonAddress() string {
	if w.socket != "" {
		return w.socket
	}
	return "/run/test/d.sock"
}
func (w *crewWindow) StoreID() string {
	if w.store != "" {
		return w.store
	}
	return "store-1"
}

// fire runs the timers set so far, as their time coming would.
func (w *crewWindow) fire() {
	ts := w.timers
	w.timers = nil
	for _, f := range ts {
		f()
	}
}

func listedScopes(t *testing.T, dir string) []string {
	t.Helper()
	es, _ := os.ReadDir(filepath.Join(dir, ".crew-scopes"))
	var out []string
	for _, e := range es {
		id, err := agents.ParseCrewFileName(e.Name())
		if err != nil {
			t.Fatalf("a name in .crew-scopes that is not crewFileName's: %q: %v", e.Name(), err)
		}
		out = append(out, id)
	}
	return out
}

// TestAWindowHoldsOneScopeAcrossReconnects (docs/decisions/crew.md#scopes-and-fenced-ownership):
// the first connection claims a new scope and lists it; every later one reattaches with the same
// run token, the same scope and epoch; renewals keep the lease; a second window, its own run token,
// gets a scope of its own.
func TestAWindowHoldsOneScopeAcrossReconnects(t *testing.T) {
	d, dir := newCrewDaemonForHost(), t.TempDir()
	w := &crewWindow{d: d}
	h := NewHost(w, nil, dir, HostHooks{})
	h.Connected()
	scope, epoch, ok := h.held()
	if !ok || !strings.HasPrefix(scope, "autodoc:") || epoch != 1 {
		t.Fatalf("the first claim: %q epoch %d (%v), notices %v", scope, epoch, ok, w.notices)
	}
	if got := listedScopes(t, dir); len(got) != 1 || got[0] != scope {
		t.Fatalf("listed %v, want %s", got, scope)
	}
	h.Connected() // a reconnect
	if s, e, _ := h.held(); s != scope || e != epoch {
		t.Fatalf("after a reconnect: %s epoch %d, want the same %s epoch %d", s, e, scope, epoch)
	}
	d.clock.Advance(80 * time.Second)
	w.fire() // a renewal
	d.clock.Advance(80 * time.Second)
	other := NewHost(&crewWindow{d: d}, nil, dir, HostHooks{})
	other.Connected()
	if s, _, ok := other.held(); !ok || s == scope {
		t.Fatalf("a second window, its renewed neighbour's scope still held: %q (%v), want a scope of its own", s, ok)
	}
	if len(w.notices) != 0 {
		t.Errorf("notices %v, want none", w.notices)
	}
}

// TestACrashedWindowsScopeComesBack (docs/decisions/crew.md#scopes-and-fenced-ownership): a window
// that ends without releasing keeps its scope until its lease lapses; then the next window claims
// it back, the oldest listed first, at the next epoch, before it would make a new one. A clean quit
// releases the scope at once.
func TestACrashedWindowsScopeComesBack(t *testing.T) {
	d, dir := newCrewDaemonForHost(), t.TempDir()
	crashed := NewHost(&crewWindow{d: d}, nil, dir, HostHooks{})
	crashed.Connected()
	scope, epoch, _ := crashed.held()
	past := time.Now().Add(-time.Hour) // listed earlier than any other: the successor tries it first
	if err := os.Chtimes(filepath.Join(dir, ".crew-scopes", agents.CrewFileName(scope)), past, past); err != nil {
		t.Fatal(err)
	}
	early := NewHost(&crewWindow{d: d}, nil, dir, HostHooks{})
	early.Connected()
	if s, _, _ := early.held(); s == scope {
		t.Fatal("a window took a crashed window's scope while its lease held")
	}
	d.clock.Advance(91 * time.Second)
	successor := NewHost(&crewWindow{d: d}, nil, dir, HostHooks{})
	successor.Connected()
	if s, e, _ := successor.held(); s != scope || e != epoch+1 {
		t.Fatalf("the successor: %s epoch %d, want the crashed window's %s at epoch %d", s, e, scope, epoch+1)
	}
	successor.Stopped() // a clean quit
	next := NewHost(&crewWindow{d: d}, nil, dir, HostHooks{})
	next.Connected()
	if s, _, _ := next.held(); s != scope {
		t.Fatalf("after a clean quit: %s, want the released %s at once", s, scope)
	}
}

// TestAStoreFailureMintsNoScope: a claim the daemon fails (not busy) leaves the window without a
// scope, says so once an outage, however often its retries fail, and tries again later: a failure
// never mints an identity in place of the listed scope it could not claim.
func TestAStoreFailureMintsNoScope(t *testing.T) {
	d, dir := newCrewDaemonForHost(), t.TempDir()
	crashed := NewHost(&crewWindow{d: d}, nil, dir, HostHooks{})
	crashed.Connected()
	scope, _, _ := crashed.held()
	d.clock.Advance(91 * time.Second)
	d.failing = scope
	w := &crewWindow{d: d}
	h := NewHost(w, nil, dir, HostHooks{})
	h.Connected()
	if _, _, ok := h.held(); ok || len(listedScopes(t, dir)) != 1 || len(w.notices) != 1 {
		t.Fatalf("a failed claim: held %v, listed %v, notices %v; want none, only the crashed window's, one", ok, listedScopes(t, dir), w.notices)
	}
	w.fire() // a retry while the store still fails: the outage was told of already
	if _, _, ok := h.held(); ok || len(w.notices) != 1 {
		t.Fatalf("a retry that failed again: held %v, notices %v; want none, still the one", ok, w.notices)
	}
	d.failing = ""
	w.fire() // the retry
	if s, _, ok := h.held(); !ok || s != scope {
		t.Fatalf("the retry after the store came back: %q (%v), want the listed %s", s, ok, scope)
	}
	// a later outage is told of again
	d.failing = scope
	h.claim()
	if len(w.notices) != 2 {
		t.Fatalf("a claim failing after one held: notices %v, want a second", w.notices)
	}
}

// TestALostScopeIsClaimedAgain: when another owner took the window's scope (a takeover while it was
// away), its next renewal is refused for a stale epoch, and the window claims a scope again and says
// it moved.
func TestALostScopeIsClaimedAgain(t *testing.T) {
	d, dir := newCrewDaemonForHost(), t.TempDir()
	w := &crewWindow{d: d}
	h := NewHost(w, nil, dir, HostHooks{})
	h.Connected()
	scope, _, _ := h.held()
	if _, err := d.m.Takeover(context.Background(), scope, "someone-else", ""); err != nil {
		t.Fatal(err)
	}
	w.fire() // the renewal, refused
	if s, _, ok := h.held(); !ok || s == scope {
		t.Fatalf("after losing %s: %q (%v), want a scope claimed again", scope, s, ok)
	}
	if len(w.notices) != 1 || !strings.Contains(w.notices[0], "lost its crew scope") {
		t.Fatalf("notices %v, want one saying the scope moved", w.notices)
	}
}

// TestADaemonWithoutCrewLeavesTheWindowQuiet: a daemon with no crew verbs (one before protocol 37, or
// a test's) leaves the window without a scope, says nothing and sets no retry: the next connection
// asks again.
func TestADaemonWithoutCrewLeavesTheWindowQuiet(t *testing.T) {
	d, dir := newCrewDaemonForHost(), t.TempDir()
	d.none = true
	w := &crewWindow{d: d}
	h := NewHost(w, nil, dir, HostHooks{})
	h.Connected()
	if _, _, ok := h.held(); ok || len(w.notices) != 0 || len(w.timers) != 0 || len(listedScopes(t, dir)) != 0 {
		t.Fatalf("a daemon without crew: held %v, notices %v, %d timers, listed %v; want none of them", ok, w.notices, len(w.timers), listedScopes(t, dir))
	}
	d.none = false
	h.Connected() // a newer daemon, after a restart
	if _, _, ok := h.held(); !ok {
		t.Fatal("the next connection, to a daemon with crew, claimed nothing")
	}
}

// markedText is the marked test language: a message's id and its arguments, so a cell sees that a
// notice came through the catalog, and which message it was.
func markedText(id string, args ...any) string {
	parts := []string{"⟪" + id + "⟫"}
	for _, a := range args {
		parts = append(parts, fmt.Sprint(a))
	}
	return strings.Join(parts, " ")
}

func (w *crewWindow) Tr(id string) string { return w.Trf(id) }
func (w *crewWindow) Trf(id string, args ...any) string {
	if w.marked {
		return markedText(id, args...)
	}
	return feature.Fill(englishText(id), args...)
}

// optString is p's i-th parameter as a string, "" when it isn't sent (an optional one).
func optString(p []any, i int) string {
	if i < len(p) {
		s, _ := p[i].(string)
		return s
	}
	return ""
}

// TestAScopeIsListedOnce, for whoever comes later, and keeps its place among them.
func TestAScopeIsListedOnce(t *testing.T) {
	base := t.TempDir()
	if l := ListedScopes(base); len(l) != 0 {
		t.Fatalf("listed at first: %v", l)
	}
	for i, scope := range []string{"autodoc:a", "autodoc:b"} {
		if err := ListScope(base, scope); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(time.Duration(i-10) * time.Minute)
		if err := os.Chtimes(filepath.Join(base, ".crew-scopes", agents.CrewFileName(scope)), at, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := ListScope(base, "autodoc:a"); err != nil {
		t.Fatal(err)
	}
	if l := ListedScopes(base); !slices.Equal(l, []string{"autodoc:a", "autodoc:b"}) {
		t.Errorf("listed: %v", l)
	}
}
