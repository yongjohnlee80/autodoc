package tui

import (
	"context"
	"errors"
	"maps"

	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// ANOTHER PROGRAM'S GRANTS IN ITS WINDOW. AutoDoc keeps its grants in the lua.grants preference
// (luagate.go). Another program's are the daemon's, by the program's name: grants.list and
// grants.set. Each window holds a copy. A grant holds once the daemon has answered; a revoke holds
// at once, from what the window lays over its copy, and one that failed keeps holding.

// grantChange is one change the user made.
type grantChange struct {
	holder string
	caps   []string
	on     bool
	then   func(err error) // on the loop, once. nil error: the daemon stored it. May be nil
}

// told runs w's then, when it has one: Agent permissions' revoke has none.
func (w grantChange) told(err error) {
	if w.then != nil {
		w.then(err)
	}
}

type grantKey struct{ holder, capability string }

// productGrants is a product window's grants. All of it is the loop's.
type productGrants struct {
	copy map[string]map[string]bool // the daemon's, as the newest answer kept had it. Never in prefs
	rev  int64                      // copy's
	gen  uint64                     // the session generation adopted for grants; 0: none
	read bool                       // gen's first grants.list has answered
	// prefsRead is that this store's preferences have been read once: the refused starts are among them
	prefsRead bool

	waiting []grantChange // never sent, in the order made
	out     *grantChange  // the one change out to the daemon; nil for none

	// store is the store the copy, the changes and the marks are of: the last adopted
	// connection's. A decision about one store's grants is never carried to another's
	store string

	recovery   uint64 // not 0: nothing is sent until the read asked under this number answers
	recoveries uint64 // the last number given to a recovery
	shown      uint64 // the last recovery whose failed read was shown

	reads uint64 // the last number given to a read of any kind
	// need is not 0 while a change by another window has been told and not yet read: any read of
	// that number or later meets it. since is the first read asked for it: later changes raise
	// need, never since, so a backend that hangs is not trusted longer for being told of more.
	// stale is that a read from since on failed, so the copy may hold what was taken back: nothing
	// is granted until need is met
	need, since uint64
	stale       bool

	revoking     map[grantKey]int  // revokes of it waiting or out; lowered by that revoke's own answer
	revokeFailed map[grantKey]bool // a revoke of it failed, or its answer was lost
}

// errGrantReadLate is a read of the grants the daemon did not answer in time.
var errGrantReadLate = errors.New("the backend did not answer in time")

// granted is whether holder may use capability now: the daemon's copy less what the user is taking
// back. The copy is empty from dropGrants until the adopted generation's first read is kept, so
// everything is refused meanwhile. The checks read it from prefs.luaGrants, which showGrants and
// applyPrefs set from it at every change.
func (h *Host) granted(holder, capability string) bool {
	k := grantKey{holder, capability}
	return !h.grants.stale && h.grants.copy[holder][capability] && h.grants.revoking[k] == 0 && !h.grants.revokeFailed[k]
}

// answersRead is run each time the preferences are read, and at a connection's first read of a
// product's grants: once all that the user answered before is known, the questions that waited for
// it are asked and the plugins' starts decided.
func (h *Host) answersRead() {
	if h.product != nil && !(h.grants.prefsRead && h.grants.read && !h.grants.stale) {
		return
	}
	h.luaPrefsRead = true
	h.rejoinAgents()   // the session's, whose profiles are known now
	h.askLuaGrants()   // a gated script's question waits for the answers already given
	h.decideLaunches() // so does a plugin's start with AutoDoc (pluginlaunch.go)
}

// effectiveGrants is what granted answers true for, of every key of the copy. A new map a call.
func (h *Host) effectiveGrants() map[string]map[string]bool {
	all := map[string]map[string]bool{}
	for holder, caps := range h.grants.copy {
		for c := range caps {
			if h.granted(holder, c) {
				if all[holder] == nil {
					all[holder] = map[string]bool{}
				}
				all[holder][c] = true
			}
		}
	}
	return all
}

// showGrants publishes the effective grants where the features read them: prefs.Value answers
// feature.PrefGrants from prefs.luaGrants. Nothing is written to the store under that name.
func (h *Host) showGrants() {
	h.prefs.luaGrants = h.effectiveGrants()
	h.reg.PreferencesChanged()
}

// changeProductGrants takes one change (grantKeeper.changeGrants, for a product). A revoke holds from here: granted answers false for it at once. A
// grant holds only when its answer has been taken.
func (h *Host) changeProductGrants(holder string, caps []string, on bool, then func(error)) {
	g := &h.grants
	if !on {
		if g.revoking == nil {
			g.revoking = map[grantKey]int{}
		}
		for _, c := range caps {
			g.revoking[grantKey{holder, c}]++
		}
	}
	// queued before it is shown: showGrants calls the features at once, and a change one of them
	// makes goes behind this one
	g.waiting = append(g.waiting, grantChange{holder, caps, on, then})
	if !on {
		h.showGrants()
	}
	h.pumpGrants()
}

// pumpGrants is the one place a change is sent: the first waiting, when the host has adopted a
// generation, none is out and no recovery is open. Everything else changes the state and calls it,
// so a change is sent once, whoever calls and however often. The generation is the host's own,
// never the session's at that moment: the session publishes a new client off the loop, before the
// host has opened that connection's recovery.
func (h *Host) pumpGrants() {
	g := &h.grants
	if g.gen == 0 || g.out != nil || g.recovery != 0 || len(g.waiting) == 0 {
		return
	}
	c := g.waiting[0] // a copy: the slot does not point into the queue's array
	w := &c
	g.waiting, g.out = g.waiting[1:], w
	gen := g.gen
	caps := make([]any, len(w.caps)) // the wire's codec takes no []string
	for i, c := range w.caps {
		caps[i] = c
	}
	do(h, func(ctx context.Context) feature.AnswerOf[store.Grants] {
		res, err := h.callAt(ctx, gen, "grants.set", w.holder, caps, w.on)
		return grantsAnswer(res, err)
	}, func(a feature.AnswerOf[store.Grants]) {
		if g.gen != gen || g.out != w {
			return // an earlier generation's: dropGrants settled it
		}
		g.out = nil
		if a.Err() != nil {
			h.grantFailed(gen, *w, a.Err())
		} else {
			kept := h.takeGrants(gen, a.Value)
			h.settleRevoke(*w, false)
			if w.on && kept { // the daemon's answer to the user's own Allow, and it is the copy
				for _, c := range w.caps {
					delete(g.revokeFailed, grantKey{w.holder, c})
				}
			}
			h.showGrants() // once, after the copy and what is laid over it, before the requester is told
			w.told(nil)
		}
		h.pumpGrants()
	})
}

// grantFailed is a change the daemon refused, or whose answer did not come. It is not sent again:
// the daemon may have stored it, and another window may have changed the same grant since. The
// recovery opens first, so a change made from inside what follows waits for it. A call that failed
// with its connection may be told of here before the watch tells of the connection (dropGrants): that
// is an answer lost all the same, and nothing is decided from the copy until the next one is read.
func (h *Host) grantFailed(gen uint64, w grantChange, err error) {
	told := err
	if h.connectionEnded(gen) {
		told, h.luaPrefsRead = errGrantAnswerLost, false
	}
	h.settleRevoke(w, true)
	h.recoverGrants()
	h.showGrants()
	h.failed(h.tr("autodoc.notice.luagate.save_the_permission"), err)
	w.told(told)
}

// connectionEnded is whether the connection of generation gen is gone. A client is done before any
// of its calls fails for that, so a call's own failure is never told of too early to see it.
func (h *Host) connectionEnded(gen uint64) bool {
	done := h.session.Done()
	if done == nil || h.session.Gen() != gen {
		return true
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// settleRevoke takes a revoke's own count off revoking. One that failed leaves its capabilities in
// revokeFailed: still refused here.
func (h *Host) settleRevoke(w grantChange, failed bool) {
	if w.on {
		return
	}
	g := &h.grants
	for _, c := range w.caps {
		k := grantKey{w.holder, c}
		if g.revoking[k]--; g.revoking[k] <= 0 {
			delete(g.revoking, k)
		}
		if failed {
			if g.revokeFailed == nil {
				g.revokeFailed = map[grantKey]bool{}
			}
			g.revokeFailed[k] = true
		}
	}
}

// recoverGrants opens a recovery: nothing is sent until a read asked for it, on the adopted
// generation, has answered. One already open is replaced, so only the newest read closes it.
func (h *Host) recoverGrants() {
	h.grants.recoveries++
	h.grants.recovery = h.grants.recoveries
	h.readGrants(h.grants.recovery)
}

// loadGrants is a plain read: at a grants.changed event of this program, and when the event cursor
// expired. It updates the copy under the order of rev and has no part in a recovery. The event is
// told once, so the read is owed until one that was asked after it has answered.
func (h *Host) loadGrants() {
	if h.grants.gen == 0 {
		return // the next connection starts with a read
	}
	h.grants.need = h.grants.reads + 1
	if h.grants.since == 0 {
		h.grants.since = h.grants.need
	}
	h.readGrants(0)
}

// readGrants asks grants.list on the adopted generation and takes its answer as any is. Asked for
// recovery n, and n still the one open, it closes the recovery and runs the pump. With no
// generation adopted nothing is asked: adoptGrants reads.
func (h *Host) readGrants(n uint64) {
	g := &h.grants
	gen := g.gen
	if gen == 0 {
		return
	}
	g.reads++
	seq := g.reads
	// The copy is trusted while the read is on its way, so the read has an end of its own: one the
	// daemon neither answers nor refuses in seams.grantReadWait has failed, and is dropped.
	ended := false
	read, drop := context.WithCancel(h.ctx)
	h.after(h.seams.grantReadWait, func() {
		if !ended && g.gen == gen {
			ended = true
			drop()
			h.grantReadFailed(gen, n, seq, errGrantReadLate)
		}
	})
	do(h, func(context.Context) feature.AnswerOf[store.Grants] {
		res, err := h.callAt(read, gen, "grants.list")
		return grantsAnswer(res, err)
	}, func(a feature.AnswerOf[store.Grants]) {
		drop()
		if ended || g.gen != gen {
			return
		}
		ended = true
		if a.Err() != nil {
			h.grantReadFailed(gen, n, seq, a.Err())
			return
		}
		h.takeGrants(gen, a.Value)
		again := !g.read
		g.read = true
		if g.need != 0 && seq >= g.need {
			again = again || g.stale
			g.need, g.since, g.stale = 0, 0, false
		}
		h.showGrants()
		if n != 0 && n == g.recovery {
			g.recovery = 0
			h.pumpGrants()
		}
		if again {
			h.answersRead()
		}
	})
}

// grantReadFailed is read seq, asked for recovery n or for none, that failed. While what it was
// asked for is still owed it is asked again after seams.grantReadRetry: a recovery's while that one
// is open, shown once; and one owed for another window's change, with nothing granted meanwhile and
// the questions waiting, since what was taken back is not known.
func (h *Host) grantReadFailed(gen, n, seq uint64, err error) {
	g := &h.grants
	if g.need != 0 && seq >= g.since && !g.stale {
		g.stale, h.luaPrefsRead = true, false
		h.showGrants()
		h.failed(h.tr("autodoc.notice.luagate.read_the_permissions"), err)
	}
	if n == 0 {
		h.after(h.seams.grantReadRetry, func() {
			if g.gen == gen && g.need != 0 && seq == g.reads { // no other read was asked since
				h.readGrants(0)
			}
		})
		return
	}
	if n != g.recovery {
		return
	}
	if g.shown != n {
		g.shown = n
		h.failed(h.tr("autodoc.notice.luagate.read_the_permissions"), err)
	}
	h.after(h.seams.grantReadRetry, func() {
		if g.gen == gen && g.recovery == n {
			h.readGrants(n)
		}
	})
}

// takeGrants keeps an answer asked on the adopted generation whose rev is not below the copy's,
// and answers whether it did. Kept, it drops every key of revokeFailed the answer no longer holds.
// It does not publish: its caller runs showGrants once the marks are settled too.
func (h *Host) takeGrants(gen uint64, a store.Grants) bool {
	g := &h.grants
	if g.gen != gen || a.Rev < g.rev {
		return false
	}
	g.copy, g.rev = a.Holders, a.Rev
	maps.DeleteFunc(g.revokeFailed, func(k grantKey, _ bool) bool { return !g.copy[k.holder][k.capability] })
	return true
}

// dropGrants is the host letting go of its connection's grants: Host.start runs it on the loop
// before it asks the session to connect, the first time and every later one. From here no
// generation is the host's: nothing is sent, no answer is kept, and every check refuses. The
// changes waiting stay: they were never sent.
func (h *Host) dropGrants() {
	g := &h.grants
	g.gen, g.read, g.recovery, g.copy, g.rev, g.need, g.since, g.stale = 0, false, 0, nil, 0, 0, 0, false
	h.luaPrefsRead = false // the questions wait for the next connection's first read
	w := g.out
	g.out = nil
	if w != nil { // out on the connection that is going: its answer is lost
		h.settleRevoke(*w, true)
	}
	h.showGrants() // the empty copy, before anything is told
	if w != nil {
		w.told(errGrantAnswerLost) // never sent again, on this connection or the next
	}
}

// adoptGrants takes the generation of the Connect that succeeded, on the loop, in its callback, and
// asks its first read; the changes waiting go when that is kept. They were decided about the store
// before: with another one there now they are told so and not made, and the marks go with them.
func (h *Host) adoptGrants() {
	g := &h.grants
	before := g.store
	g.gen, g.store = h.session.Gen(), h.session.StoreID()
	var left []grantChange
	if before != "" && before != g.store {
		left, g.waiting = g.waiting, nil
		g.revoking, g.revokeFailed = nil, nil
		g.prefsRead = false        // the refused starts are the other store's until this one's are in (loadPrefs)
		h.plugins.launchServices() // each start not running is this store's to decide, once they are
	}
	h.recoverGrants()
	h.resumePrefs()
	if len(left) > 0 {
		h.failed(h.tr("autodoc.notice.luagate.save_the_permission"), errGrantStoreMoved)
	}
	for _, w := range left {
		w.told(errGrantStoreMoved)
	}
}

// grantsAnswer is grants.list's or grants.set's answer, {rev, holders: {holder: {capability: true}}}.
func grantsAnswer(res any, err error) feature.AnswerOf[store.Grants] {
	out := store.Grants{Holders: map[string]map[string]bool{}}
	if err != nil {
		return feature.Answered(out, err)
	}
	m, _ := res.(map[string]any)
	rev, ok := m["rev"].(int64)
	holders, hok := m["holders"].(map[string]any)
	if !ok || !hok {
		return feature.Answered(out, errors.New("the backend's grants are not as this program reads them"))
	}
	out.Rev = rev
	for holder, v := range holders {
		caps, _ := v.(map[string]any)
		for c, on := range caps {
			if on, _ := on.(bool); on {
				if out.Holders[holder] == nil {
					out.Holders[holder] = map[string]bool{}
				}
				out.Holders[holder][c] = true
			}
		}
	}
	return feature.Answered(out, nil)
}
