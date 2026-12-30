package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/yongjohnlee80/autodoc/script"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// GATED LUA SCRIPTS' GRANTS (docs/decisions/contract.md#grants-are-remembered-as-a-yes): a gated
// script (a package, M8) declares what it needs as it loads, autodoc.requires{…}; the program asks
// once, and remembers a yes in the lua.grants preference. Only a yes is kept: Confirm.qml's every
// other way out (No, Esc, closing, another question, quitting) runs OnCancel alike, so a refusal
// asks again at the next start rather than ever being a dismissal remembered. A call without its
// grant answers nil and why (script.Grants, script/gate.go); a grant given later works at once.

// luaAsk is one script's requires{…}, waiting to be asked.
type luaAsk struct {
	script string
	caps   []string
}

// grantKeeper is where the user's answers about grants are kept, when it is not the lua.grants
// preference: the Host sets it for another program's window (productgrants.go), whose grants are
// the daemon's. What is kept is read from prefs.luaGrants either way.
type grantKeeper struct {
	// changeGrants gives holder caps, or takes them back, and tells then, which may be nil, once it
	// is kept or has failed. nil: the preference keeps them.
	changeGrants func(holder string, caps []string, on bool, then func(err error))
	// grantsOf names the store whose grants the window shows. A question is about the store it was
	// asked over: a Yes given after the window has moved to another is no answer about that one's
	grantsOf func() string
}

// errGrantStoreMoved is what a change is told when the window has moved to another store than the
// one it was decided about.
var errGrantStoreMoved = errors.New("the backend serves another store by now")

// errGrantAnswerLost is what a change is told when its connection went before its answer came.
var errGrantAnswerLost = errors.New("the connection was lost before the backend answered")

// grantsAsked is what a question about a grant keeps from when it is asked, for grantLua.
func (h *Host) grantsAsked() string {
	if h.grantsOf == nil {
		return ""
	}
	return h.grantsOf()
}

// luaGrants is script.Grants over the grants kept.
type luaGrants struct{ h *Host }

func (g luaGrants) Granted(script, capability string) bool {
	return g.h.prefs.luaGrants[script][capability]
}

// Request queues the question, asked once the file has loaded and the answers given are known.
func (g luaGrants) Request(script string, caps []string) {
	if a := g.h.luaShown; a != nil && a.script == script && slices.Equal(a.caps, caps) {
		return // its card is open: the one answer it gets answers this retry too
	}
	for _, a := range g.h.luaAsks {
		if a.script == script && slices.Equal(a.caps, caps) {
			return // asked already, not answered yet: an agent retrying asks once
		}
	}
	g.h.luaAsks = append(g.h.luaAsks, luaAsk{script, caps})
	g.h.p.Post(g.h.askLuaGrants)
}

// loadGated loads one gated script under the user's grants.
func (h *Host) loadGated(script, name string, src []byte) error {
	return h.scripts.LoadGated(script, name, src, luaGrants{h})
}

// askLuaGrants asks the first waiting script about the capabilities it has no grant for, one card
// at a time: its answer asks the next.
func (h *Host) askLuaGrants() {
	if !h.luaPrefsRead || h.luaAsking {
		return
	}
	if h.asker.Pending {
		return // another card is open: a grant waits its turn rather than replace it (onIdle resumes)
	}
	for len(h.luaAsks) > 0 {
		a := h.luaAsks[0]
		h.luaAsks = h.luaAsks[1:]
		var open []string
		for _, c := range a.caps {
			if !h.prefs.luaGrants[a.script][c] {
				open = append(open, c)
			}
		}
		if len(open) == 0 {
			continue
		}
		h.luaAsking, h.luaShown = true, &a
		asked := h.grantsAsked()
		next := func() { h.luaAsking, h.luaShown = false, nil; h.p.Post(h.askLuaGrants) }
		who := h.trf("autodoc.question.luagate.the_lua_script", a.script)
		if name, ok := strings.CutPrefix(a.script, "plugin:"); ok {
			who = h.trf("autodoc.question.luagate.the_plugin_s_lua_package", name)
		} else if name, ok := strings.CutPrefix(a.script, "agent:"); ok { // the editor socket's (editorsocket.go ungranted)
			who = h.trf("autodoc.question.luagate.the_agent", name)
		}
		h.ask(feature.Question{
			Title: h.trf("autodoc.question.luagate.let_use", who, strings.Join(open, ", ")),
			Text:  luaGrantText(h.trf, open),
			Yes:   h.tr("autodoc.question.luagate.allow"), No: h.tr("autodoc.question.luagate.not_now"),
			OnYes:    func() { h.allowLua(a.script, open, asked, next) },
			OnCancel: func() { h.grantAnswered(a.script, open, grantRefused); next() },
		})
		return
	}
}

// allowLua is the card's Allow: script is told once its grant is kept, from what holds then (a
// revoke of one of caps made since refuses it), and next asks the next card.
func (h *Host) allowLua(script string, caps []string, asked string, next func()) {
	h.grantLua(script, caps, asked, func(err error) {
		how := grantAllowed
		if err != nil {
			how = grantUnsaved
		} else if slices.ContainsFunc(caps, func(c string) bool { return !h.prefs.luaGrants[script][c] }) {
			how = grantRefused
		}
		h.grantAnswered(script, caps, how)
		next()
	})
}

// grantLua remembers that script may use caps, and tells then once it is kept. asked is
// grantsAsked's as the user was asked.
func (h *Host) grantLua(script string, caps []string, asked string, then func(err error)) {
	if h.changeGrants != nil {
		if asked != h.grantsOf() {
			then(errGrantStoreMoved)
			return
		}
		h.changeGrants(script, caps, true, then)
		return
	}
	all := map[string]map[string]bool{}
	for s, g := range h.prefs.luaGrants {
		all[s] = maps.Clone(g)
	}
	if all[script] == nil {
		all[script] = map[string]bool{}
	}
	for _, c := range caps {
		all[script][c] = true
	}
	b, _ := json.Marshal(all)
	h.setPref(prefLuaGrants, string(b), func(p *prefs) { p.luaGrants = all })
	then(nil)
}

// revokeLua takes caps back from script (docs/decisions/contract.md#a-grant-can-be-taken-back): its
// next call needing one is refused and asks again, as a first one does. A holder left with none is
// dropped from the preference.
func (h *Host) revokeLua(script string, caps []string) {
	if h.changeGrants != nil {
		h.changeGrants(script, caps, false, nil)
		return
	}
	all := map[string]map[string]bool{}
	for s, g := range h.prefs.luaGrants {
		all[s] = maps.Clone(g)
	}
	for _, c := range caps {
		delete(all[script], c)
	}
	if len(all[script]) == 0 {
		delete(all, script)
	}
	b, _ := json.Marshal(all)
	h.setPref(prefLuaGrants, string(b), func(p *prefs) { p.luaGrants = all })
}

// RevokeGrants is revokeLua, for Agent permissions (grants.go).
func (c core) RevokeGrants(holder string, caps []string) { c.h.revokeLua(holder, caps) }

// luaGrantText says what each capability lets a script do, a line each, in the language trf (a
// Host's trf, or inEnglish{}.Trf) says it in.
func luaGrantText(trf func(string, ...any) string, caps []string) string {
	var b strings.Builder
	for _, c := range caps {
		id, ok := feature.CapabilityText[c]
		if !ok {
			id = "autodoc.question.luagate.a_capability_autodoc_does_not_know"
		}
		fmt.Fprintf(&b, "%s: %s\n", c, trf(id))
	}
	b.WriteString(trf("autodoc.question.luagate.not_now_refuses_until_the_next_start"))
	return b.String()
}

var _ script.Grants = luaGrants{}

// grantOutcome is how a request for a grant ended.
type grantOutcome int

const (
	grantRefused grantOutcome = iota // the user's No, or a revoke since
	grantAllowed
	grantUnsaved // the user allowed it and it could not be kept: not used, and not the user's No
)

// grantAnswered tells the requester the user's answer: an agent (agent:<codename>), by the crew,
// as the user's own mail, so it retries the refused call, or stops, instead of retrying blind
// (crew.grantAnswered); a window with no crew scope says nothing, and the refusal it gave says so
// too (editorVerb). A gated Lua script or package (plugin:<name> for a plugin's) hears the grant
// event, its own handlers only (luaevents.go), so it can resume what the refusal stopped.
func (h *Host) grantAnswered(requester string, caps []string, how grantOutcome) {
	allowed := how == grantAllowed
	if h.onGrantAnswered != nil {
		h.onGrantAnswered(requester, caps, allowed)
	}
	if codename, ok := strings.CutPrefix(requester, "agent:"); ok {
		if h.crew != nil && how != grantUnsaved { // the crew's mail says allowed or not: neither is so
			h.crew.GrantAnswered(codename, caps, allowed)
		}
		return
	}
	event := map[string]any{"capabilities": caps, "allowed": allowed}
	if how == grantUnsaved {
		event["failed"] = true
	}
	h.emitLuaFor(requester, "grant", event)
}

// crewHeld is the window's crew scope, when it holds one.
func (h *Host) crewHeld() (scope string, epoch int64, ok bool) {
	if h.crew == nil {
		return "", 0, false
	}
	return h.crew.Held()
}
