package tui

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// standInName is the program the cells run the UI as.
const standInName = "standin"

// standInProduct is a program that is not AutoDoc, with folders of its own.
func standInProduct(t *testing.T) *Product {
	t.Helper()
	dir := t.TempDir()
	p := &Product{Name: standInName, Title: "Stand-in", Autodoc: filepath.Join(dir, "autodoc"), ConfigDir: filepath.Join(dir, "config"), StateDir: filepath.Join(dir, "state")}
	for _, d := range []string{p.ConfigDir, p.StateDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.valid(); err != nil {
		t.Fatal(err)
	}
	return p
}

// runProduct is runTUI as another program than AutoDoc, on d, with its grants read.
func runProduct(t *testing.T, sess *Session) *running {
	t.Helper()
	r := runTUI(t, sess.As(standInName).NoOlder(), productOptions(Options{}, standInProduct(t)))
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
	r := runTUI(t, sess.As(standInName).NoOlder(), productOptions(Options{}, standInProduct(t)))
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

// TestALaunchQuestionWaitsForGrantsThatAreKnown: a plugin's start is asked about while another card
// is open. Another window then allows it, and the read that follows fails. As the card frees, the
// question is not shown: nothing is known of the grants. When a read answers, the plugin starts from
// the grant and is not asked about; one that was not allowed is asked about then.
func TestALaunchQuestionWaitsForGrantsThatAreKnown(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	sess := NewSession(d.sock, nil)
	var fail atomic.Bool
	sess.SetCallError(func(method string) error {
		if method == "grants.list" && fail.Load() {
			return errors.New("not now")
		}
		return nil
	})
	r := runProduct(t, sess)
	var started []string // the loop's
	onLoop(r, func() bool {
		r.h.asker.Ask(feature.Question{Title: "something else?"})
		for _, name := range []string{"allowed", "open"} {
			r.h.launchConsent(name, name, func() { started = append(started, name) })
		}
		return true
	})
	if _, err := d.db.SetGrants(context.Background(), standInName, launchHolder("allowed"), []string{launchCapability}, true); err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	onLoop(r, func() bool { r.h.loadGrants(); return true })
	r.waitWithin(t, "the failed read", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.grants.stale }) })
	if onLoop(r, func() bool { r.h.asker.Rejected(); r.h.asker.Closed(); return r.h.asker.Pending }) {
		t.Fatal("a plugin's start is asked about over grants that are not known")
	}
	fail.Store(false)
	r.waitWithin(t, "the start that was allowed", daemonWait, func() bool { return onLoop(r, func() bool { return len(started) > 0 }) })
	r.waitWithin(t, "the other's question", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.asker.Pending && r.h.launchAsking["open"] })
	})
	onLoop(r, func() bool { r.h.asker.Accepted(); r.h.asker.Closed(); return true })
	r.waitWithin(t, "the other's start", daemonWait, func() bool { return onLoop(r, func() bool { return len(started) > 1 }) })
	if got := onLoop(r, func() []string { return started }); !reflect.DeepEqual(got, []string{"allowed", "open"}) {
		t.Errorf("started %q, want each once", got)
	}
}

// TestAnAnswerAboutOneStoresLaunchIsNoneAboutAnothers: a plugin's start is asked about over store A,
// and the session reaches a daemon of store B with the card still open. No is not kept in B, and Yes
// starts nothing: B has no answer of its own, so its question is asked, and that answer is B's.
// Where B has refused the plugin already, neither asks again.
func TestAnAnswerAboutOneStoresLaunchIsNoneAboutAnothers(t *testing.T) {
	for _, c := range []struct {
		name         string
		yes, refused bool
	}{{"No", false, false}, {"Yes", true, false}, {"Yes, refused there", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			sock := restartSock(t)
			notes := map[string][]string{"kb": {"a.md", "a\n"}}
			a := startDaemonWith(t, sock, notes, daemonOpts{version: "vA"})
			sess, g := NewSession(sock, nil), &held{}
			sess.SetBeforeCall(g.wait)
			r := runProduct(t, sess)
			started := 0 // the loop's
			onLoop(r, func() bool { r.h.launchConsent("p", "P", func() { started++ }); return true })
			r.waitWithin(t, "the card over A", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.asker.Pending }) })
			g.shut("preference.list")
			a.stop()
			opts := daemonOpts{version: "vB", prefs: maps.Clone(testPrefs)}
			if c.refused {
				opts.prefs[prefPluginLaunchDeclined] = `["p"]`
			}
			b := startDaemonWith(t, sock, notes, opts)
			r.waitWithin(t, "B's grants", daemonWait, func() bool {
				return onLoop(r, func() bool { return r.h.session.Version() == "vB" && r.h.grants.read })
			})
			if onLoop(r, func() bool { return r.h.luaPrefsRead }) {
				t.Error("the starts refused in A stand for B's, whose preferences are not in")
			}
			g.open("preference.list")
			r.waitWithin(t, "B's preferences", daemonWait, func() bool {
				return onLoop(r, func() bool { return r.h.session.Version() == "vB" && r.h.luaPrefsRead })
			})
			answer := func() {
				onLoop(r, func() bool {
					if c.yes {
						r.h.asker.Accepted()
					} else {
						r.h.asker.Rejected()
					}
					r.h.asker.Closed()
					return true
				})
			}
			answer()
			if onLoop(r, func() bool { return started != 0 || r.h.grants.out != nil || len(r.h.grants.waiting) > 0 }) {
				t.Error("a Yes over A started the plugin, or is on its way to B")
			}
			if got := onLoop(r, func() string { return r.h.prefs.Value(prefPluginLaunchDeclined) }); !c.refused && got != "[]" && got != "" {
				t.Errorf("a No over A is B's: %s", got)
			}
			if asks := onLoop(r, func() bool { return r.h.asker.Pending && r.h.launchAsking["p"] }); asks == c.refused {
				t.Fatalf("asked again about B: %v, with B's own refusal %v", asks, c.refused)
			}
			if c.refused {
				return
			}
			answer()
			r.waitWithin(t, "B's own answer", daemonWait, func() bool {
				if c.yes {
					return onLoop(r, func() bool { return started == 1 })
				}
				return launchPref(t, b, prefPluginLaunchDeclined) == `["p"]`
			})
			if stored(t, b, launchHolder("p"), launchCapability) != c.yes {
				t.Errorf("B's grant after a %s of its own is wrong", c.name)
			}
		})
	}
}

// TestALaunchAnsweredBetweenTwoStoresIsDecidedByTheSecond: a plugin's start, asked about over store
// A, is answered while the window has no connection, or its Yes is lost with the connection. Store B
// is the next. Nothing of it is kept in B: a start B allows runs, once and with no card, and one B
// has no answer for is asked about.
func TestALaunchAnsweredBetweenTwoStoresIsDecidedByTheSecond(t *testing.T) {
	for _, c := range []struct {
		name               string
		yes, lost, allowed bool
	}{
		{"Yes, allowed there", true, false, true}, {"Yes, no answer there", true, false, false},
		{"Yes, lost on its way", true, true, false}, {"No, allowed there", false, false, true}, {"No, no answer there", false, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			sock := restartSock(t)
			notes := map[string][]string{"kb": {"a.md", "a\n"}}
			opts := daemonOpts{version: "vB"}
			if c.allowed {
				opts.grants = map[string][]string{launchHolder("p"): {launchCapability}}
			}
			a := startDaemonWith(t, sock, notes, daemonOpts{version: "vA"})
			sess, g := NewSession(sock, nil), &held{}
			sess.SetBeforeCall(g.wait)
			r := runProduct(t, sess)
			started := 0 // the loop's
			onLoop(r, func() bool { r.h.launchConsent("p", "P", func() { started++ }); return true })
			r.waitWithin(t, "the card over A", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.asker.Pending }) })
			answer := func() {
				onLoop(r, func() bool {
					if c.yes {
						r.h.asker.Accepted()
					} else {
						r.h.asker.Rejected()
					}
					r.h.asker.Closed()
					return true
				})
			}
			if c.lost {
				g.shut("grants.set")
				answer()
				r.waitWithin(t, "the Yes on its way", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.grants.out != nil }) })
			}
			a.stop()
			r.waitWithin(t, "no connection", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.grants.gen == 0 }) })
			if c.lost {
				g.open("grants.set")
			} else {
				answer()
			}
			b := startDaemonWith(t, sock, notes, opts)
			if c.allowed {
				r.waitWithin(t, "the start B allows", daemonWait, func() bool { return onLoop(r, func() bool { return started > 0 }) })
				if onLoop(r, func() bool { return r.h.asker.Pending }) {
					t.Error("asked about a start B allows")
				}
			} else {
				r.waitWithin(t, "the question about B", daemonWait, func() bool {
					return onLoop(r, func() bool { return r.h.session.Version() == "vB" && r.h.asker.Pending && r.h.launchAsking["p"] })
				})
				if stored(t, b, launchHolder("p"), launchCapability) {
					t.Error("a Yes over A is kept in B")
				}
			}
			if got := launchPref(t, b, prefPluginLaunchDeclined); got != "" && got != "[]" {
				t.Errorf("a No over A is kept in B: %s", got)
			}
			if n := onLoop(r, func() int { return started }); n != 0 && !c.allowed || n > 1 {
				t.Errorf("started %d times", n)
			}
		})
	}
}

// heldPref holds the first write of the preference name before it is sent, until release: the
// writes after it wait.
func heldPref(sess *Session, name string) (held chan struct{}, release func()) {
	held, freed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	sess.SetBeforeCall(func(method string, p []any) {
		if method == "preference.set" && len(p) > 0 && p[0] == name {
			once.Do(func() { close(held); <-freed })
		}
	})
	return held, func() { close(freed) }
}

// refuse asks about the start of name on r and refuses it, behind a zoom that is on its way when
// behind is set. held is closed as the write that is held (heldPref) goes out.
func refuse(t *testing.T, r *running, behind bool, held chan struct{}, name string, start func()) {
	t.Helper()
	out := func() {
		t.Helper()
		select {
		case <-held:
		case <-time.After(daemonWait):
			t.Fatal("the write to be held never went out")
		}
	}
	if behind {
		onLoop(r, func() bool { r.h.storePref(prefZoom, "110"); return true })
		out()
	}
	onLoop(r, func() bool { r.h.launchConsent(name, name, start); return true })
	r.waitWithin(t, "the card", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.asker.Pending }) })
	onLoop(r, func() bool { r.h.asker.Rejected(); r.h.asker.Closed(); return true })
	if got := onLoop(r, func() string { return r.h.prefs.Value(prefPluginLaunchDeclined) }); got != `["`+name+`"]` {
		t.Fatalf("refused starts %s, want %s's", got, name)
	}
	if !behind {
		out()
	}
}

// TestARefusedStartWaitingToBeStoredIsItsStoresAlone: a No over store A waits behind another
// preference's write, and the session reaches a daemon of store B, with refusals of its own. A's are
// neither shown over B's nor written there, whether the write before it ends once B is adopted or
// while there is no connection, and when the No was itself on its way.
func TestARefusedStartWaitingToBeStoredIsItsStoresAlone(t *testing.T) {
	for _, c := range []struct {
		name         string
		behind, away bool
	}{{"freed on B", true, false}, {"freed with no connection", true, true}, {"on its way itself", false, false}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			sock := restartSock(t)
			notes := map[string][]string{"kb": {"a.md", "a\n"}}
			a := startDaemonWith(t, sock, notes, daemonOpts{version: "vA"})
			sess := NewSession(sock, nil)
			first := prefPluginLaunchDeclined
			if c.behind {
				first = prefZoom
			}
			held, release := heldPref(sess, first)
			r := runProduct(t, sess)
			refuse(t, r, c.behind, held, "p", func() { t.Error("p started") })
			a.stop()
			if c.away {
				r.waitWithin(t, "no connection", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.grants.gen == 0 }) })
				release()
				r.waitWithin(t, "the refusal held", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.prefsHeld }) })
			}
			prefs := maps.Clone(testPrefs)
			prefs[prefPluginLaunchDeclined] = `["only-b"]`
			b := startDaemonWith(t, sock, notes, daemonOpts{version: "vB", prefs: prefs})
			r.waitWithin(t, "B's grants and preferences", daemonWait, func() bool {
				return onLoop(r, func() bool { return r.h.session.Version() == "vB" && r.h.luaPrefsRead })
			})
			shown := func() string { return onLoop(r, func() string { return r.h.prefs.Value(prefPluginLaunchDeclined) }) }
			if got := shown(); got != `["only-b"]` {
				t.Errorf("the refused starts over B are %s", got)
			}
			if !c.away {
				release()
			}
			r.waitWithin(t, "nothing left to write", daemonWait, func() bool {
				return onLoop(r, func() bool { return len(r.h.prefWrites) == 0 && r.h.prefsLoading == 0 && !r.h.prefsHeld })
			})
			if got, kept := shown(), launchPref(t, b, prefPluginLaunchDeclined); got != `["only-b"]` || kept != `["only-b"]` {
				t.Errorf("the refused starts over B are %s, and %s in its store", got, kept)
			}
		})
	}
}

// TestARefusedStartWaitsForItsOwnStore: as above, and the window connects to the same store again:
// the No is shown all along, and stored there.
func TestARefusedStartWaitsForItsOwnStore(t *testing.T) {
	for _, away := range []bool{false, true} {
		t.Run(map[bool]string{false: "freed once back", true: "freed with no store adopted"}[away], func(t *testing.T) {
			t.Parallel()
			d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
			sess := NewSession(d.sock, nil)
			held, release := heldPref(sess, prefZoom)
			r := runProduct(t, sess)
			refuse(t, r, true, held, "p", func() { t.Error("p started") })
			first := onLoop(r, func() uint64 { return r.h.grants.gen })
			if away {
				onLoop(r, func() bool { r.h.dropGrants(); return true }) // as start does before it connects
				release()
				r.waitWithin(t, "the refusal held", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.prefsHeld }) })
				if got := launchPref(t, d, prefPluginLaunchDeclined); got != "" {
					t.Errorf("written with no store adopted: %s", got)
				}
			}
			onLoop(r, func() bool { r.h.start(); return true })
			r.waitWithin(t, "the store again", daemonWait, func() bool {
				return onLoop(r, func() bool { return r.h.grants.gen != 0 && r.h.grants.gen != first && r.h.luaPrefsRead })
			})
			if got := onLoop(r, func() string { return r.h.prefs.Value(prefPluginLaunchDeclined) }); got != `["p"]` {
				t.Errorf("the refused starts shown are %s", got)
			}
			if !away {
				release()
			}
			r.waitWithin(t, "the refusal stored", daemonWait, func() bool { return launchPref(t, d, prefPluginLaunchDeclined) == `["p"]` })
		})
	}
}

// TestAYesThatFailsWithItsConnectionIsDecidedByTheNext: the call that stores a Yes fails with its
// connection, and the window hears of the call first. The same store comes back, and has the grant:
// the plugin starts, with no card. A daemon that refuses the grant, its connection as it was, ends the
// question: it is not asked again and again.
func TestAYesThatFailsWithItsConnectionIsDecidedByTheNext(t *testing.T) {
	for _, gone := range []bool{true, false} {
		t.Run(map[bool]string{true: "its connection ended", false: "refused"}[gone], func(t *testing.T) {
			t.Parallel()
			d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
			sess, g := NewSession(d.sock, nil), &held{}
			sess.SetBeforeCall(g.wait)
			r := runProduct(t, sess)
			started := 0 // the loop's
			onLoop(r, func() bool { r.h.launchConsent("p", "P", func() { started++ }); return true })
			r.waitWithin(t, "the card", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.asker.Pending }) })
			g.shut("grants.set")
			defer g.open("grants.set")
			onLoop(r, func() bool { r.h.asker.Accepted(); r.h.asker.Closed(); return true })
			r.waitWithin(t, "the Yes on its way", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.grants.out != nil }) })
			if gone { // the daemon stored it, and its answer went with the connection
				if _, err := d.db.SetGrants(context.Background(), standInName, launchHolder("p"), []string{launchCapability}, true); err != nil {
					t.Fatal(err)
				}
			}
			onLoop(r, func() bool { // the call's failure, before anything the watch posts
				if gone {
					sess.Close()
				}
				w := *r.h.grants.out
				r.h.grants.out = nil
				r.h.grantFailed(r.h.grants.gen, w, errors.New("the call failed"))
				if gone {
					r.h.start() // the watch's part: it leaves a session that was closed on purpose alone
				}
				return true
			})
			if gone {
				r.waitWithin(t, "the start the store allows", daemonWait, func() bool { return onLoop(r, func() bool { return started == 1 }) })
			} else {
				r.waitWithin(t, "the read after the failure", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.grants.recovery == 0 }) })
			}
			if onLoop(r, func() bool {
				return r.h.asker.Pending || r.h.launchAsking["p"] || len(r.h.launchWaiting) > 0 || !gone && started > 0
			}) {
				t.Error("asked again, or started without a grant")
			}
		})
	}
}

// launchPlugins is o with pl, the cell's own plugins, in place of the program's folder.
func launchPlugins(o Options, pl Plugins) Options { o.Plugins = pl; return o }

// TestAnotherStoreDecidesTheStartsAgain: a plugin that starts with the program is refused over store
// A, and that is stored. The daemon that comes next serves store B, which allows it: it starts,
// though the program was not started again.
func TestAnotherStoreDecidesTheStartsAgain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installPlugin2(t, dir, "atstart", "service", "echo", "start = \"launch\"\n")
	sock := restartSock(t)
	notes := map[string][]string{"kb": {"a.md", "a\n"}}
	a := startDaemonWith(t, sock, notes, daemonOpts{version: "vA"})
	r := runTUI(t, NewSession(sock, nil).As(standInName).NoOlder(), launchPlugins(productOptions(Options{}, standInProduct(t)), Plugins{Dir: dir, LogDir: t.TempDir(), Socket: sock}))
	stopPluginRunsAtTheEnd(t, r)
	r.waitWithin(t, "the card over A", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.asker.Pending && r.h.launchAsking["atstart"] }) })
	onLoop(r, func() bool { r.h.asker.Rejected(); r.h.asker.Closed(); return true })
	r.waitWithin(t, "the refusal in A", daemonWait, func() bool { return launchPref(t, a, prefPluginLaunchDeclined) == `["atstart"]` })
	a.stop()
	startDaemonWith(t, sock, notes, daemonOpts{version: "vB", grants: map[string][]string{launchHolder("atstart"): {launchCapability}}})
	r.waitWithin(t, "the start B allows", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.plugins.running["atstart"] != nil }) })
}

// TestAnAnswerOlderThanTheCopyEndsNothing: an answer whose rev is below the copy's is not kept: the
// copy, and a failed revoke's mark, stay. One of another generation is not kept either. A newer one
// without the key ends the mark, so a later grant of it by any window holds.
func TestAnAnswerOlderThanTheCopyEndsNothing(t *testing.T) {
	h := newHost(NewSession("unused", nil), productOptions(Options{}, standInProduct(t)))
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

// TestADecisionAboutOneStoreIsNotCarriedToAnother: with store A, an Allow and a revoke wait behind a
// recovery, a revoke has failed, and a card is open. The session then reaches a daemon of store B.
// None of A's decisions is written to B or holds there, whoever waited is told, and a Yes on the
// card opened over A grants nothing. To the same store the queue is kept (TestAChangeWaitsFor…).
func TestADecisionAboutOneStoreIsNotCarriedToAnother(t *testing.T) {
	t.Parallel()
	sock := restartSock(t)
	notes := map[string][]string{"kb": {"a.md", "a\n"}}
	a := startDaemonWith(t, sock, notes, daemonOpts{version: "vA"})
	if _, err := a.db.SetGrants(context.Background(), standInName, "s", []string{"kept"}, true); err != nil {
		t.Fatal(err)
	}
	sess, sent := NewSession(sock, nil), &sentGrants{}
	var fail atomic.Bool
	sess.SetBeforeCall(sent.record)
	sess.SetCallError(func(method string) error {
		if fail.Load() && (method == "grants.set" || method == "grants.list") {
			return errors.New("lost")
		}
		return nil
	})
	r := runProduct(t, sess)
	fail.Store(true) // the recovery the first failure opens never closes on A
	if err := r.changed(t, "s", "kept", false); err == nil {
		t.Fatal("the revoke was to fail")
	}
	var told []error // the loop's
	var answered []bool
	onLoop(r, func() bool {
		r.h.changeGrants("s", []string{"allowed"}, true, func(err error) { told = append(told, err) })
		r.h.changeGrants("s", []string{"kept"}, false, func(err error) { told = append(told, err) })
		r.h.onGrantAnswered = func(_ string, _ []string, allowed bool) { answered = append(answered, allowed) }
		r.h.luaPrefsRead = true
		luaGrants{r.h}.Request("card.lua", []string{"editor.write"})
		return true
	})
	r.waitWithin(t, "the card over A", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.luaAsking && r.h.asker.Pending }) })
	before := len(sent.all())
	a.stop()
	b := startDaemonWith(t, sock, notes, daemonOpts{version: "vB"})
	if _, err := b.db.SetGrants(context.Background(), standInName, "s", []string{"kept"}, true); err != nil {
		t.Fatal(err)
	}
	fail.Store(false)
	r.waitWithin(t, "B's grants", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.session.Version() == "vB" && r.h.grants.read })
	})
	if !onLoop(r, func() bool {
		return len(told) == 2 && errors.Is(told[0], errGrantStoreMoved) && errors.Is(told[1], errGrantStoreMoved)
	}) {
		t.Error("the changes that waited were not told that the store is another")
	}
	if !r.granted("s", "kept") {
		t.Error("a revoke of A's grant refuses B's")
	}
	r.keys(t, key('a')) // Allow, on the card opened over A
	r.waitWithin(t, "the card's answer", daemonWait, func() bool { return onLoop(r, func() bool { return len(answered) == 1 }) })
	if onLoop(r, func() bool { return answered[0] }) || r.granted("card.lua", "editor.write") {
		t.Error("a Yes over A granted a capability on B")
	}
	if err := r.changed(t, "s", "new", true); err != nil { // what is sent from here goes behind all that was
		t.Fatal(err)
	}
	if got := sent.all()[before:]; !reflect.DeepEqual(got, []string{"+s/new"}) {
		t.Errorf("sent to B: %q, want its own change alone", got)
	}
	if stored(t, b, "s", "allowed") || stored(t, b, "card.lua", "editor.write") {
		t.Error("a decision about A is stored in B")
	}
}

// TestAnotherWindowsRevokeIsHeardThoughItsReadFails: another window's revoke is told by an event,
// or lost with an expired cursor, and the read that follows fails. From the failure nothing is
// granted, no question is asked, and the read is asked again until it answers: then what was taken
// back is refused and the rest is held again. A plain read does not close an open recovery.
func TestAnotherWindowsRevokeIsHeardThoughItsReadFails(t *testing.T) {
	for _, how := range []string{"the event", "an expired cursor"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			d := startDaemonWith(t, "", map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{events: true})
			for _, c := range []string{"taken", "kept"} {
				if _, err := d.db.SetGrants(context.Background(), standInName, "s", []string{c}, true); err != nil {
					t.Fatal(err)
				}
			}
			sess := NewSession(d.sock, nil)
			var fail, expire atomic.Bool
			var failed atomic.Int32
			sess.SetCallError(func(method string) error {
				switch {
				case method == "grants.list" && fail.Load():
					failed.Add(1)
					return errors.New("not now")
				case method == "sys.events" && expire.CompareAndSwap(true, false):
					return &golibrpc.Error{Code: rpc.CodeCursorExpired, Message: "too far behind"}
				}
				return nil
			})
			r := runProduct(t, sess)
			if !r.granted("s", "taken") || !r.granted("s", "kept") {
				t.Fatal("the grants were not read")
			}
			fail.Store(true)
			if how == "the event" {
				other := runProduct(t, NewSession(d.sock, nil))
				if err := other.changed(t, "s", "taken", false); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := d.db.SetGrants(context.Background(), standInName, "s", []string{"taken"}, false); err != nil {
					t.Fatal(err)
				}
				expire.Store(true)
			}
			r.waitWithin(t, "a failed read", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.grants.stale }) })
			if r.granted("s", "taken") || r.granted("s", "kept") || r.shownGrants("s", "taken") || onLoop(r, func() bool { return r.h.luaPrefsRead }) {
				t.Error("a copy known to be out of date still grants, or a question would be asked over it")
			}
			r.waitWithin(t, "the read asked again", daemonWait, func() bool { return failed.Load() >= 2 })
			fail.Store(false)
			r.waitWithin(t, "the read that answers", daemonWait, func() bool { return r.granted("s", "kept") })
			if r.granted("s", "taken") || !onLoop(r, func() bool { return r.h.luaPrefsRead }) {
				t.Error("the revoke was not heard, or the questions still wait")
			}
		})
	}
}

// TestAReadThatHangsCountsAsFailed: another window's revoke is told, and the read that follows is
// neither answered nor refused, while more changes keep being told, each with a read of its own.
// The window trusts what it has for the wait of the first such read and no longer.
func TestAReadThatHangsCountsAsFailed(t *testing.T) {
	const wait = 700 * time.Millisecond
	sm := tune(t)
	sm.grantReadWait, sm.grantReadRetry = wait, 50*time.Millisecond
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	set := func(capability string, on bool) {
		t.Helper()
		if _, err := d.db.SetGrants(context.Background(), standInName, "s", []string{capability}, on); err != nil {
			t.Fatal(err)
		}
	}
	set("taken", true)
	set("kept", true)
	sess, g := NewSession(d.sock, nil), &held{}
	sess.SetBeforeCall(g.wait)
	r := runProduct(t, sess)
	g.shut("grants.list")
	set("taken", false)
	began := time.Now()
	onLoop(r, func() bool { r.h.loadGrants(); return true })
	if !r.granted("s", "taken") {
		t.Error("the copy is refused while its read is only on its way")
	}
	for r.granted("s", "taken") {
		if time.Since(began) > 20*wait {
			t.Fatal("a revoked capability is held for as long as the read hangs")
		}
		time.Sleep(wait / 4) // told of more, sooner than any read is late
		onLoop(r, func() bool { r.h.loadGrants(); return true })
	}
	if took := time.Since(began); took < wait/2 {
		t.Errorf("the copy was refused after %s, want its read's own wait of %s", took, wait)
	}
	if r.granted("s", "kept") {
		t.Error("a copy known to be out of date still grants")
	}
	g.open("grants.list")
	r.waitWithin(t, "a read that answers", daemonWait, func() bool { return r.granted("s", "kept") })
	if r.granted("s", "taken") {
		t.Error("the revoke was not heard")
	}
}
