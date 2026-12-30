package tui

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// standInName is the program the cells run the UI as.
const standInName = "standin"

// runProduct is runTUI as another program than AutoDoc, on d, with its grants read.
func runProduct(t *testing.T, sess *Session) *running {
	t.Helper()
	r := runTUI(t, sess.As(standInName).NoOlder(), Options{Product: &Product{Name: standInName}})
	r.waitWithin(t, "the program's grants", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.luaPrefsRead }) })
	return r
}

// sentGrants records each grants.set a session sends, in order, as "+holder/cap" or "-holder/cap".
type sentGrants struct {
	mu   sync.Mutex
	sent []string
}

func (s *sentGrants) record(method string, params []any) {
	if method != "grants.set" {
		return
	}
	sign := "-"
	if params[2].(bool) {
		sign = "+"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, sign+params[0].(string)+"/"+params[1].([]any)[0].(string))
}

func (s *sentGrants) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.sent...)
}

// stored is what the daemon keeps for the program.
func stored(t *testing.T, d *daemon, holder, capability string) bool {
	t.Helper()
	g, err := d.db.Grants(context.Background(), standInName)
	if err != nil {
		t.Fatal(err)
	}
	return g.Holders[holder][capability]
}

// changed makes one change on the loop and waits for what its requester is told.
func (r *running) changed(t *testing.T, holder, capability string, on bool) error {
	t.Helper()
	told := make(chan error, 1)
	r.h.p.Post(func() { r.h.changeGrants(holder, []string{capability}, on, func(err error) { told <- err }) })
	var err error
	got := false
	r.waitWithin(t, "the change's answer", daemonWait, func() bool {
		select {
		case err = <-told:
			got = true
		default:
		}
		return got
	})
	return err
}

func (r *running) granted(holder, capability string) bool {
	return onLoop(r, func() bool { return r.h.granted(holder, capability) })
}

// shownGrants is what Agent permissions reads.
func (r *running) shownGrants(holder, capability string) bool {
	return onLoop(r, func() bool { return feature.GrantsOf(r.h.prefs.Value(feature.PrefGrants))[holder][capability] })
}

// TestAProductsGrantsAreTheDaemonsAndItsOwn: a grant and a revoke in a product's window are the
// daemon's, under the program's name; AutoDoc's lua.grants is as it was, and an AutoDoc window on
// the same daemon grants the holder nothing. A second window of the program follows both changes.
func TestAProductsGrantsAreTheDaemonsAndItsOwn(t *testing.T) {
	t.Parallel()
	d := startDaemonWith(t, "", map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{events: true})
	r, second := runProduct(t, NewSession(d.sock, nil)), runProduct(t, NewSession(d.sock, nil))
	doc := runTUI(t, NewSession(d.sock, nil), Options{})
	doc.connected(t)
	if err := r.changed(t, "plugin:x", "editor.write", true); err != nil {
		t.Fatalf("a grant: %v", err)
	}
	if !r.granted("plugin:x", "editor.write") || !r.shownGrants("plugin:x", "editor.write") || !stored(t, d, "plugin:x", "editor.write") {
		t.Fatal("a stored grant is not held, not listed, or not the daemon's")
	}
	second.waitWithin(t, "the grant in the second window", daemonWait, func() bool { return second.granted("plugin:x", "editor.write") })
	if onLoop(doc, func() bool { return doc.h.prefs.luaGrants["plugin:x"]["editor.write"] }) {
		t.Error("AutoDoc's window holds the other program's grant")
	}
	if err := r.changed(t, "plugin:x", "editor.write", false); err != nil {
		t.Fatalf("a revoke: %v", err)
	}
	if r.granted("plugin:x", "editor.write") || stored(t, d, "plugin:x", "editor.write") {
		t.Error("a stored revoke is still held")
	}
	second.waitWithin(t, "the revoke in the second window", daemonWait, func() bool { return !second.granted("plugin:x", "editor.write") })
	prefs, err := d.db.Preferences(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v := prefs[feature.PrefGrants]; v != "" {
		t.Errorf("AutoDoc's lua.grants is %q, want it never written", v)
	}
}

// TestAGrantHoldsOnlyOnceStoredAndARevokeAtOnce: while the daemon has not answered, a grant is not
// held and a revoke is. A grant refused is not held. A revoke refused stays refused, through the
// read that shows the grant still stored, and the preferences read again bring nothing back; the
// user's own Allow does.
func TestAGrantHoldsOnlyOnceStoredAndARevokeAtOnce(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	sess := NewSession(d.sock, nil)
	var refuse atomic.Bool
	sess.SetCallError(func(method string) error {
		if method == "grants.set" && refuse.Load() {
			return &golibrpc.Error{Code: golibrpc.CodeInternal, Message: "not today"}
		}
		return nil
	})
	r := runProduct(t, sess)
	before := onLoop(r, func() bool {
		r.h.changeGrants("s", []string{"a"}, true, nil)
		return r.h.granted("s", "a")
	})
	if before {
		t.Error("a grant is held before the daemon answered")
	}
	r.waitWithin(t, "the grant", daemonWait, func() bool { return r.granted("s", "a") })

	refuse.Store(true)
	if err := r.changed(t, "s", "b", true); err == nil || r.granted("s", "b") {
		t.Errorf("a grant the daemon refused: told %v, held %v", err, r.granted("s", "b"))
	}
	at := onLoop(r, func() bool {
		r.h.changeGrants("s", []string{"a"}, false, nil)
		return r.h.granted("s", "a")
	})
	if at || r.shownGrants("s", "a") {
		t.Error("a revoke waits for the daemon")
	}
	r.waitWithin(t, "the read after the failed revoke", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.grants.out == nil && r.h.grants.recovery == 0 && r.h.grants.copy["s"]["a"] })
	})
	onLoop(r, func() bool { r.h.loadGrants(); r.h.loadPrefs(); return true })
	r.waitWithin(t, "the preferences read again", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.prefsLoading == 0 }) })
	if r.granted("s", "a") || r.shownGrants("s", "a") || !stored(t, d, "s", "a") {
		t.Error("a failed revoke is undone without the user's word")
	}
	refuse.Store(false)
	if err := r.changed(t, "s", "a", true); err != nil || !r.granted("s", "a") || !r.shownGrants("s", "a") {
		t.Errorf("the user's own Allow after a failed revoke: %v, held %v", err, r.granted("s", "a"))
	}
	onLoop(r, func() bool { r.h.loadPrefs(); return true })
	r.waitWithin(t, "the preferences read again", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.prefsLoading == 0 }) })
	if !r.granted("s", "a") || !r.shownGrants("s", "a") {
		t.Error("reading the preferences took a grant away")
	}
}

// TestEachChangeIsSentOnceInOrder: A fails with B waiting, and A's requester makes C: each is sent
// once, A, B, C, whatever reads answer meanwhile. A revoke with no requester panics nowhere.
func TestEachChangeIsSentOnceInOrder(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	sess, sent := NewSession(d.sock, nil), &sentGrants{}
	sess.SetBeforeCall(sent.record)
	var first atomic.Bool
	sess.SetCallError(func(method string) error {
		if method == "grants.set" && first.CompareAndSwap(false, true) {
			return errors.New("lost")
		}
		return nil
	})
	r := runProduct(t, sess)
	onLoop(r, func() bool {
		r.h.changeGrants("s", []string{"a"}, true, func(error) { r.h.changeGrants("s", []string{"c"}, true, nil) })
		r.h.changeGrants("s", []string{"b"}, false, nil)
		r.h.loadGrants()
		return true
	})
	r.waitWithin(t, "the last change", daemonWait, func() bool { return r.granted("s", "c") })
	if got, want := sent.all(), []string{"+s/a", "-s/b", "+s/c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

// TestAChangeWaitsForItsConnectionsFirstRead: changes made while the session has its new client and
// the host has not adopted it are not sent before that connection's first read, and are sent once.
// The change that was out when the connection went is told its answer is lost, and never sent again.
func TestAChangeWaitsForItsConnectionsFirstRead(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	sess := NewSession(d.sock, nil)
	var mu sync.Mutex
	var order []string
	var out atomic.Int32
	sess.SetBeforeCall(func(method string, params []any) {
		if method == "grants.set" || method == "grants.list" {
			mu.Lock()
			order = append(order, method)
			mu.Unlock()
		}
		if method == "grants.set" && out.Add(1) == 1 {
			sess.Close() // the connection goes with the change on its way
		}
	})
	r := runProduct(t, sess)
	mu.Lock()
	order = nil
	mu.Unlock()
	lost := r.changed(t, "s", "a", true)
	if lost == nil {
		t.Fatal("a change whose connection went was told it is stored")
	}
	onLoop(r, func() bool {
		r.h.changeGrants("s", []string{"b"}, true, nil)
		r.h.start() // connects again: the host lets go first
		if r.h.grants.gen != 0 {
			t.Error("the host keeps a generation while the session connects")
		}
		r.h.changeGrants("s", []string{"c"}, true, nil)
		return true
	})
	r.waitWithin(t, "both changes", daemonWait, func() bool { return r.granted("s", "b") && r.granted("s", "c") })
	mu.Lock()
	defer mu.Unlock()
	sets, lists := 0, 0
	for _, m := range order[1:] { // after the one that was lost
		if m == "grants.list" {
			lists++
		} else if sets++; lists == 0 {
			t.Error("a change was sent before the new connection's first read")
		}
	}
	if sets != 2 {
		t.Errorf("%d changes sent after the lost one, want the two that waited: %q", sets, order)
	}
	if r.granted("s", "a") {
		t.Error("the change that was lost is held")
	}
}

// held is a gate a session's calls of one verb wait at, while it is shut.
type held struct {
	mu   sync.Mutex
	gate map[string]chan struct{}
}

func (g *held) shut(verb string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.gate == nil {
		g.gate = map[string]chan struct{}{}
	}
	g.gate[verb] = make(chan struct{})
}

func (g *held) open(verb string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	close(g.gate[verb])
	delete(g.gate, verb)
}

func (g *held) wait(verb string, _ []any) {
	g.mu.Lock()
	c := g.gate[verb]
	g.mu.Unlock()
	if c != nil {
		<-c
	}
}

// TestARequestWaitsForTheGrantsAlreadyGiven: before a connection's first read of the grants a
// request opens no card, and a capability already held is not asked about once the read answers:
// at the first connection, and after a reconnect, when the preferences are long read.
func TestARequestWaitsForTheGrantsAlreadyGiven(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	if _, err := d.db.SetGrants(context.Background(), standInName, "s", []string{"a"}, true); err != nil {
		t.Fatal(err)
	}
	sess, g := NewSession(d.sock, nil), &held{}
	sess.SetBeforeCall(g.wait)
	g.shut("grants.list")
	r := runTUI(t, sess.As(standInName).NoOlder(), Options{Product: &Product{Name: standInName}})
	for _, when := range []string{"at the start", "after a reconnect"} {
		r.waitWithin(t, "the preferences, "+when, daemonWait, func() bool {
			return onLoop(r, func() bool {
				return r.h.connected && r.h.grants.prefsRead && r.h.prefsLoading == 0 && r.h.grants.gen != 0
			})
		})
		if onLoop(r, func() bool {
			luaGrants{r.h}.Request("s", []string{"a"})
			r.h.askLuaGrants()
			return r.h.luaAsking || r.h.granted("s", "a")
		}) {
			t.Errorf("%s: a card is open, or the grant held, before the grants were read", when)
		}
		g.open("grants.list")
		r.waitWithin(t, "the grant, "+when, daemonWait, func() bool { return r.granted("s", "a") })
		if onLoop(r, func() bool { r.h.askLuaGrants(); return r.h.luaAsking || len(r.h.luaAsks) != 0 }) {
			t.Errorf("%s: a capability already held is asked about", when)
		}
		g.shut("grants.list")
		onLoop(r, func() bool { r.h.start(); return true })
	}
	g.open("grants.list")
}

// TestAnAllowIsAnsweredByWhatWasStored: Allow on a script's card. The requester is told nothing,
// and the capability is refused, until the daemon answers; a write it refuses is neither held nor
// told as allowed; the next request asks again, and is told allowed once stored.
func TestAnAllowIsAnsweredByWhatWasStored(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	sess, g := NewSession(d.sock, nil), &held{}
	sess.SetBeforeCall(g.wait)
	var refuse atomic.Bool
	sess.SetCallError(func(method string) error {
		if method == "grants.set" && refuse.Load() {
			return errors.New("not today")
		}
		return nil
	})
	r := runProduct(t, sess)
	var told []bool // the loop's
	onLoop(r, func() bool {
		r.h.onGrantAnswered = func(_ string, _ []string, allowed bool) { told = append(told, allowed) }
		return true
	})
	allow := func() {
		t.Helper()
		onLoop(r, func() bool { luaGrants{r.h}.Request("s.lua", []string{"editor.write"}); return true })
		r.waitWithin(t, "the card", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.luaAsking && r.h.asker.Pending }) })
		r.keys(t, key('a'))
	}
	answers := func(n int) bool { return onLoop(r, func() bool { return len(told) == n }) }

	refuse.Store(true)
	allow()
	r.waitWithin(t, "the failure's answer", daemonWait, func() bool { return answers(1) })
	if onLoop(r, func() bool { return told[0] }) || r.granted("s.lua", "editor.write") {
		t.Error("a grant that was not saved is held, or told as allowed")
	}
	r.waitKept(t, "save the permission")
	r.waitWithin(t, "the read after the failure", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.grants.recovery == 0 }) })

	refuse.Store(false)
	g.shut("grants.set")
	allow()
	r.waitWithin(t, "the change on its way", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.grants.out != nil }) })
	if !answers(1) || r.granted("s.lua", "editor.write") {
		t.Error("the requester was answered, or the grant held, before the daemon answered")
	}
	g.open("grants.set")
	r.waitWithin(t, "the answer", daemonWait, func() bool { return answers(2) })
	if !onLoop(r, func() bool { return told[1] }) || !r.granted("s.lua", "editor.write") {
		t.Error("a stored grant is not told as allowed, or not held")
	}
}

// TestAPluginStartsFromTheStoredGrant: Yes on a plugin's start card starts it once the daemon has
// the grant, not beside the question.
func TestAPluginStartsFromTheStoredGrant(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	sess, g := NewSession(d.sock, nil), &held{}
	sess.SetBeforeCall(g.wait)
	r := runProduct(t, sess)
	g.shut("grants.set")
	started := 0 // the loop's
	onLoop(r, func() bool { r.h.launchConsent("p", "P", func() { started++ }); return true })
	r.waitWithin(t, "the card", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.launchAsking["p"] && r.h.asker.Pending }) })
	r.keys(t, key('y'))
	r.waitWithin(t, "the change on its way", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.grants.out != nil }) })
	if onLoop(r, func() bool { return started != 0 }) {
		t.Error("the plugin started before its grant was stored")
	}
	g.open("grants.set")
	r.waitWithin(t, "the plugin's start", daemonWait, func() bool { return onLoop(r, func() bool { return started == 1 }) })
	if !stored(t, d, launchHolder("p"), launchCapability) {
		t.Error("the plugin started and the daemon has no grant for it")
	}
}

// TestAnAnswerOlderThanTheCopyEndsNothing: an answer whose rev is below the copy's is not kept: the
// copy, and a failed revoke's mark, stay. One of another generation is not kept either. A newer one
// without the key ends the mark, so a later grant of it by any window holds.
func TestAnAnswerOlderThanTheCopyEndsNothing(t *testing.T) {
	h := newHost(NewSession("unused", nil), Options{Product: &Product{Name: standInName}})
	k := grantKey{"s", "a"}
	with := func(rev int64, on bool) store.Grants {
		out := store.Grants{Rev: rev, Holders: map[string]map[string]bool{}}
		if on {
			out.Holders["s"] = map[string]bool{"a": true}
		}
		return out
	}
	h.grants.gen = 2
	if !h.takeGrants(2, with(5, true)) || !h.granted("s", "a") {
		t.Fatal("the first answer was not kept")
	}
	h.grants.revoking = map[grantKey]int{k: 1} // as changeGrants leaves it
	h.settleRevoke(grantChange{holder: "s", caps: []string{"a"}}, true)
	for name, kept := range map[string]bool{
		"an older rev":          h.takeGrants(2, with(4, false)),
		"an earlier generation": h.takeGrants(1, with(9, false)),
	} {
		if kept || h.grants.rev != 5 || !h.grants.revokeFailed[k] || h.granted("s", "a") {
			t.Errorf("%s: kept %v, rev %d, mark %v, held %v; want nothing changed", name, kept, h.grants.rev, h.grants.revokeFailed[k], h.granted("s", "a"))
		}
	}
	if !h.takeGrants(2, with(6, true)) || h.granted("s", "a") {
		t.Error("a read that still shows the grant brought it back")
	}
	if !h.takeGrants(2, with(7, false)) || !h.takeGrants(2, with(8, true)) || !h.granted("s", "a") {
		t.Error("once the grant was seen gone, a later one is a grant like any other")
	}
}

// TestAChangeAfterAFailureWaitsForItsOwnRead: a change fails and its read is held. A read asked for
// an event answers meanwhile: what waits is not sent for it. The failure's own read answers, and it
// goes, once.
func TestAChangeAfterAFailureWaitsForItsOwnRead(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	sess, sent := NewSession(d.sock, nil), &sentGrants{}
	var lists atomic.Int32
	own, armed := make(chan struct{}), atomic.Bool{}
	sess.SetBeforeCall(func(method string, params []any) {
		sent.record(method, params)
		if method == "grants.list" && armed.Load() && lists.Add(1) == 1 {
			<-own // the failure's own read
		}
	})
	var first atomic.Bool
	sess.SetCallError(func(method string) error {
		if method == "grants.set" && first.CompareAndSwap(false, true) {
			return errors.New("lost")
		}
		return nil
	})
	r := runProduct(t, sess)
	armed.Store(true)
	onLoop(r, func() bool {
		r.h.changeGrants("s", []string{"a"}, true, nil)
		r.h.changeGrants("s", []string{"b"}, true, nil)
		return true
	})
	r.waitWithin(t, "the failure's read on its way", daemonWait, func() bool { return lists.Load() == 1 })
	if _, err := d.db.SetGrants(context.Background(), standInName, "other", []string{"x"}, true); err != nil {
		t.Fatal(err)
	}
	onLoop(r, func() bool { r.h.loadGrants(); return true })
	r.waitWithin(t, "the event's read", daemonWait, func() bool { return r.granted("other", "x") })
	if got := sent.all(); !reflect.DeepEqual(got, []string{"+s/a"}) {
		t.Errorf("before the failure's own read, sent %q; want the first change alone", got)
	}
	close(own)
	r.waitWithin(t, "the change that waited", daemonWait, func() bool { return r.granted("s", "b") })
	if got := sent.all(); !reflect.DeepEqual(got, []string{"+s/a", "+s/b"}) {
		t.Errorf("sent %q, want each once", got)
	}
}
