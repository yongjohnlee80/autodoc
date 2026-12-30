package tui

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// PLUGINS STARTED WITH AUTODOC (docs/plugins.md#starting-with-autodoc): a service whose manifest
// says start = "launch" is a program of its own with the daemon's whole socket, so AutoDoc asks
// once before it starts one with the TUI, and remembers the answer. A Yes is a grant, the
// capability "launch" held by plugin:<name> in lua.grants, where Agent permissions shows it and can
// take it back (the next start asks again). A No is kept in tui.plugins.launchDeclined: the
// plugin is not started with AutoDoc, and the Plugins menu still starts it by hand. A card another
// question displaces is asked again once the card is free (askWhenFree); one that goes away
// unanswered (closed, the TUI quitting) remembers nothing and asks at the next start. The question
// waits for the answers already given to be read, as a Lua grant's does (luagate.go).

const (
	// launchCapability is the grant a plugin's start with AutoDoc is (lua.grants, plugin:<name>)
	launchCapability = feature.CapabilityLaunch
	// prefPluginLaunchDeclined is the plugins whose start with AutoDoc the user refused: a JSON
	// list of names. Outside tui.plugin.*, which a plugin may set itself (SetPluginPref).
	prefPluginLaunchDeclined = "tui.plugins.launchDeclined"
)

// launchAsk is one plugin's start with AutoDoc, waiting for its answer.
type launchAsk struct {
	name, title string
	start       func()
}

// launchHolder is the grants' holder a plugin's start is: the one its Lua package's grants have.
func launchHolder(name string) string { return "plugin:" + name }

// Prefs is the refused plugins' list, as the store keeps it (no chooser: the question sets it), and
// whether a plugin's pixel surface shows in a terminal (pluginsurface_cells.go): on by default.
func (pl *plugins) Prefs() []feature.PrefSpec {
	return []feature.PrefSpec{feature.ValuePref(prefPluginLaunchDeclined, "[]", nil),
		feature.ValuePref(prefPluginPixels, "true", []string{"true", "false"}).Chooser("App.pluginPixelsIndex", "App.setPluginPixelsIndex").
			Then(func(feature.PrefsView) { pl.repaintCards() })}
}

// LaunchConsent is launchConsent, for the plugins (pluginHost).
func (c core) LaunchConsent(name, title string, start func()) { c.h.launchConsent(name, title, start) }

// launchConsent queues name's start with AutoDoc, decided once the answers given are read.
func (h *Host) launchConsent(name, title string, start func()) {
	if h.launchAsking[name] || slices.ContainsFunc(h.launchWaiting, func(a launchAsk) bool { return a.name == name }) {
		return // asked already, or waiting: the plugins read anew ask once
	}
	h.launchWaiting = append(h.launchWaiting, launchAsk{name, title, start})
	h.decideLaunches()
}

// decideLaunches starts each waiting plugin allowed before, leaves each refused before, and asks
// about the rest, one card at a time after any question already open (askWhenFree). Before the
// answers are read it waits: loadPrefs calls it again.
func (h *Host) decideLaunches() {
	if !h.luaPrefsRead {
		return
	}
	waiting := h.launchWaiting
	h.launchWaiting = nil
	for _, a := range waiting {
		switch allowed, refused := launchAnswered(h.prefs, a.name); {
		case allowed:
			a.start()
		case !refused:
			h.askLaunch(a)
		}
	}
}

// launchAnswered is the answer p has for name's start with AutoDoc: allowed, refused, or neither.
func launchAnswered(p prefs, name string) (allowed, refused bool) {
	return p.luaGrants[launchHolder(name)][launchCapability],
		slices.Contains(launchDeclinedOf(p.Value(prefPluginLaunchDeclined)), name)
}

// askLaunch asks whether a's plugin starts with AutoDoc: Yes grants it and starts it, No remembers
// the refusal; neither ends with the card closed another way. The card may be free only later, or
// answered later still: a question whose answers are no longer known, or were given meanwhile, is
// not shown but decided again, and an answer about another store than the one there now is none, so
// that one's own answers decide.
func (h *Host) askLaunch(a launchAsk) {
	if h.launchAsking == nil {
		h.launchAsking = map[string]bool{}
	}
	h.launchAsking[a.name] = true
	done := func() { delete(h.launchAsking, a.name) }
	asked, moved := h.grantsAsked(), false
	again := func() { done(); h.launchConsent(a.name, a.title, a.start) }
	h.asker.AskWhenFree(feature.Question{
		Title: h.trf("autodoc.question.pluginlaunch.start_the_plugin_with_autodoc", a.title),
		Text:  h.trf("autodoc.question.pluginlaunch.it_is_a_program_of_its_own", a.name),
		Yes:   h.tr("autodoc.question.pluginlaunch.yes_start_it"),
		No:    h.tr("autodoc.question.pluginlaunch.no_not_with_autodoc"),
		Still: func() bool {
			if allowed, refused := launchAnswered(h.prefs, a.name); h.luaPrefsRead && asked == h.grantsAsked() && !allowed && !refused {
				return true
			}
			again()
			return false
		},
		OnYes: func() {
			// the plugin starts from the grant as it is kept, never beside the question
			h.grantLua(launchHolder(a.name), []string{launchCapability}, asked, func(err error) {
				// not kept in the store there is now, or not known to be: that one's answers decide.
				// Any other failure ends the question, or a daemon that refuses would have it asked for ever
				if errors.Is(err, errGrantStoreMoved) || errors.Is(err, errGrantAnswerLost) {
					again()
					return
				}
				done()
				if err == nil && h.prefs.luaGrants[launchHolder(a.name)][launchCapability] {
					a.start()
				}
			})
		},
		OnNo: func() {
			// between two connections the store is not known: the next may be another's already
			if moved = asked != h.grantsAsked() || !h.luaPrefsRead; !moved {
				h.declineLaunch(a.name)
			}
		},
		OnCancel: func() {
			if moved {
				again()
				return
			}
			done()
		},
	})
}

// declineLaunch remembers that name does not start with AutoDoc.
func (h *Host) declineLaunch(name string) {
	declined := launchDeclinedOf(h.prefs.Value(prefPluginLaunchDeclined))
	if slices.Contains(declined, name) {
		return
	}
	b, _ := json.Marshal(append(declined, name))
	core{h}.SetPref(prefPluginLaunchDeclined, string(b))
}

// launchDeclinedOf reads the preference's JSON list; anything else is none refused.
func launchDeclinedOf(s string) []string {
	var names []string
	if json.Unmarshal([]byte(s), &names) != nil {
		return nil
	}
	return names
}
