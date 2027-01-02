package tui

import (
	"flag"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/autodoc/tui/todos"
	"github.com/yongjohnlee80/golib/parse/qml"
	tuicore "github.com/yongjohnlee80/golib/tui"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
	tuikey "github.com/yongjohnlee80/golib/tui/key"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
)

// binds reports whether a generated block's Shortcuts take seq: a keyId's command holding it (the
// catalog's commands), or a fixed sequence that is it.
func binds(t *testing.T, k feature.Keyset, block, seq string) bool {
	t.Helper()
	cmds, err := k.Commands()
	if err != nil {
		t.Fatal(err)
	}
	want := tuikey.MustParse(seq)[0]
	for _, m := range regexp.MustCompile(`keyId\("([^"]+)"\)`).FindAllStringSubmatch(block, -1) {
		for _, c := range cmds {
			if c.ID == m[1] && slices.Contains(c.Keys, want) {
				return true
			}
		}
	}
	for _, m := range regexp.MustCompile(`sequence: "([^"]+)"`).FindAllStringSubmatch(block, -1) {
		if got, err := tuikey.Parse(m[1]); err == nil && got == want {
			return true
		}
	}
	return false
}

var updateKeys = flag.Bool("update", false, "rewrite the files generated from the key catalog (keys.go)")

// TestKeysAreGenerated: main.qml's Window keys and its cards' declarations, each card's
// views/<View>.qml, and docs/keymap.md's table of commands are the catalog's, the features' keys and
// cards included; -update rewrites them.
func TestKeysAreGenerated(t *testing.T) {
	h := newHost(NewSession("unused", nil), Options{})
	fs := h.features()
	if _, err := feature.NewRegistry(fs...); err != nil { // checks the keys, against the catalog
		t.Fatal(err)
	}
	k := feature.KeyCatalog(fs)
	mainQML, err := os.ReadFile("qml/main.qml")
	if err != nil {
		t.Fatal(err)
	}
	wantMain, err := k.WithGenerated(string(mainQML))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"qml/main.qml": wantMain}
	for _, c := range k.Cards {
		files["qml/views/"+c.View+".qml"] = feature.CardQML(c, k.On(c.ID))
	}
	cmds, err := k.Commands()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile("../docs/keymap.md")
	if err != nil {
		t.Fatal(err)
	}
	if files["../docs/keymap.md"], err = feature.ReplaceBlock(string(doc), keymapDocBegin, keymapDocEnd, keymapTable(cmds)); err != nil {
		t.Fatal(err)
	}
	for path, want := range files {
		if *updateKeys {
			if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s is not the key catalog's: go test ./tui -run TestKeysAreGenerated -update", path)
		}
	}
}

// Every Window key is named in the help, as help names it; every card key is on its card, and
// every card is in the help under its heading.
func TestEveryKeyIsInTheHelp(t *testing.T) {
	k := feature.KeyCatalog(nil)
	help := helpText(k, nil, nil)
	for _, key := range k.On("") {
		if !strings.Contains(help, key.Show) {
			t.Errorf("the Window's %s (%s) is not in the help", key.Seq, key.Show)
		}
	}
	for _, c := range k.Cards {
		text := k.CardText(c.Groups, k.On(c.ID))
		for _, key := range k.On(c.ID) {
			if !strings.Contains(text, key.Show+"  "+key.Does) {
				t.Errorf("%s is not on the card %s", key.Show, c.ID)
			}
		}
		if !strings.Contains(help, c.Help+"\n  "+strings.ReplaceAll(text, "\n", "\n  ")) {
			t.Errorf("the help does not hold the card %s", c.ID)
		}
	}
}

// A card a key opens: its own file and text, its keys closing it before they run, Backspace back
// to the card it came from, and its keys in the help.
func TestACardOpensFromAKey(t *testing.T) {
	agents := &keyedFake{fake: fake{name: "agents"},
		cards: []feature.Card{{ID: "agentsCard", View: "AgentsCard", Title: "SPC a — agents", Back: feature.Leader, Help: "SPC a — AGENTS"}},
		keys: []feature.Key{
			{Card: feature.Leader, Seq: "Shift+Y", Show: "Y", Does: "agents…", Opens: "agentsCard"},
			{Card: "agentsCard", Seq: "b", Show: "b", Does: "send the buffer", Run: `App.runCommand("agent.buffer")`},
			{Card: "agentsCard", Seq: "f", Show: "f", Does: "send the selection", Run: `App.runCommand("agent.selection")`},
		}}
	k := feature.KeyCatalog([]feature.Feature{agents})
	if err := k.Check(feature.MainIDs, nil); err != nil {
		t.Fatal(err)
	}
	c, _ := k.Card("agentsCard")
	qml := feature.CardQML(c, k.On("agentsCard"))
	for _, want := range []string{
		"id: agentsCard",
		`title: qsTrId("autodoc.card.agentsCard.title")`, // "SPC a — agents" in English (language_catalog_test.go)
		"text: App.agentsCardText",
		`Shortcut { sequence: "Backspace"; onActivated: { agentsCard.close(); leader.open() } }`,
		`Shortcut { sequence: keyId("autodoc.agentsCard.runCommand.agent.buffer"); onActivated: { agentsCard.close(); App.runCommand("agent.buffer") } }`,
		`helpText: qsTrId("autodoc.card.agentsCard.keyhelp")`,
	} {
		if !strings.Contains(qml, want) {
			t.Errorf("the card's QML lacks %q:\n%s", want, qml)
		}
	}
	if help := feature.CardKeyHelp(c); !strings.Contains(help, "Backspace goes back") {
		t.Errorf("the card's help line %q does not say Backspace goes back", help)
	}
	lq, _ := k.Card(feature.Leader)
	if q := feature.CardQML(lq, k.On(feature.Leader)); !strings.Contains(q, `Shortcut { sequence: keyId("autodoc.leader.open.agentsCard"); onActivated: { leader.close(); agentsCard.open() } }`) || !binds(t, k, q, "Shift+Y") {
		t.Error("SPC Y does not close SPC's card and open the agents'")
	}
	if !binds(t, k, qml, "b") || !binds(t, k, qml, "f") {
		t.Error("the agents' card's commands do not hold b and f")
	}
	if got := k.CardState()["App.agentsCardText"]; got != "b  send the buffer  f  send the selection" {
		t.Errorf("the card's text: %q", got)
	}
	main, err := k.WithGenerated(feature.KeysBegin + feature.KeysEnd + feature.CardsBegin + feature.CardsEnd + scopeBlocks())
	if err != nil || !strings.Contains(main, "    AgentsCard { id: agentsCard }\n") || !strings.Contains(main, "    Leader { id: leader }\n") {
		t.Errorf("the cards' declarations: %v\n%s", err, main)
	}
	if !strings.Contains(helpText(k, nil, nil), "SPC a — AGENTS\n  b  send the buffer") {
		t.Error("the help lacks the agents card")
	}
	if _, err := feature.KeyCatalog(nil).WithGenerated("no markers"); err == nil {
		t.Error("a main.qml without the markers was rewritten")
	}
	if _, err := feature.KeyCatalog(nil).WithGenerated(feature.KeysBegin + feature.KeysEnd + feature.CardsBegin + feature.CardsEnd); err == nil {
		t.Error("a main.qml without its panes' markers was rewritten")
	}
	// a title is its catalog message, the card's id quoted in it (language_catalog_test.go holds its text)
	if q := feature.CardQML(feature.Card{ID: "x", View: "X", Title: `say "hi" \ bye`}, nil); !strings.Contains(q, `title: qsTrId("autodoc.card.x.title")`) {
		t.Errorf("the title is not its message:\n%s", q)
	}
}

// A feature's key on SPC's card is under the group it names, in the features' order: one under AGENTS
// is after the agents' own three; one naming a group the card lacks, or none, is under MORE, last in the last column,
// and a card without groups lists its keys two a row, as ever.
func TestAFeaturesKeyIsUnderItsGroupOrMore(t *testing.T) {
	f := &keyedFake{fake: fake{name: "zz"},
		cards: []feature.Card{{ID: "zzCard", View: "ZzCard", Title: "SPC Z", Back: feature.Leader, Help: "SPC Z — ZZ"}},
		keys: []feature.Key{
			{Card: feature.Leader, Seq: "Shift+U", Show: "U", Does: "zz's card…", Group: feature.GroupAgents, Opens: "zzCard"},
			{Card: feature.Leader, Seq: "Shift+Z", Show: "Z", Does: "zz's own", Group: "ZZ", Run: "App.x()"},
			{Card: feature.Leader, Seq: "Shift+Y", Show: "Y", Does: "no group", Run: "App.y()"},
			{Card: feature.Leader, Seq: "Shift+X", Show: "X", Group: "ZZ", Run: "App.z()"}, // listed nowhere: no Does
			{Card: "zzCard", Seq: "b", Show: "b", Does: "send the buffer", Run: "App.b()"},
			{Card: "zzCard", Seq: "f", Show: "f", Does: "forward", Run: "App.f()"},
			{Card: "zzCard", Seq: "Shift+F", Show: "F", Does: "forward all", Group: feature.GroupAgents, Run: "App.g()"},
		}}
	k := feature.KeyCatalog([]feature.Feature{&agents.Agents{}, f})
	if err := k.Check(feature.MainIDs, nil); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(k.CardState()[feature.TextSource(feature.Leader)].(string), "\n")
	row, col := headingAt(t, lines, feature.GroupAgents)
	for i, want := range []string{"g  AI agent", "G  agent profiles", "a  agents…", "U  zz's card…"} {
		if got := cellAt(lines, row+1+i, col); got != want {
			t.Errorf("row %d under AGENTS holds %q, want %q:\n%s", i, got, want, strings.Join(lines, "\n"))
		}
	}
	last := feature.LeaderGroups[len(feature.LeaderGroups)-1]
	lastRow, lastCol := headingAt(t, lines, last[len(last)-1])
	row, col = headingAt(t, lines, feature.GroupMore)
	if col != lastCol || row <= lastRow {
		t.Errorf("MORE is at row %d column %d, not under %s (row %d column %d)", row, col, last[len(last)-1], lastRow, lastCol)
	}
	for i, want := range []string{"Z  zz's own", "Y  no group", ""} {
		if got := cellAt(lines, row+1+i, col); got != want {
			t.Errorf("row %d under MORE holds %q, want %q", i, got, want)
		}
	}
	if text := strings.Join(lines, "\n"); strings.Contains(text, "ZZ") || strings.Contains(text, "X  ") {
		t.Errorf("a group the card lacks is headed, or a key without Does listed:\n%s", text)
	}
	if got := k.CardState()[feature.TextSource("zzCard")]; got != "b  send the buffer  f  forward\nF  forward all" {
		t.Errorf("the card without groups: %q", got)
	}
}

// The registry refuses a sequence two keys of one place take, a card no key opens or declared twice,
// and a key on or opening a card nobody declared.
func TestTheRegistryRefusesKeysThatDoNotFit(t *testing.T) {
	for want, f := range map[string]*keyedFake{
		"the card leader's x is taken twice": {keys: []feature.Key{{Card: feature.Leader, Seq: "x", Show: "x", Does: "mine", Run: "App.x()"}}},
		"the Window's Ctrl+S is taken twice": {keys: []feature.Key{{Seq: "F2", Also: []string{"Ctrl+S"}, Run: "App.x()"}}},
		"no key opens the card lonely":       {cards: []feature.Card{{ID: "lonely", View: "Lonely"}}},
		"the card leader is declared twice":  {cards: []feature.Card{{ID: feature.Leader, View: "Other"}}, keys: []feature.Key{{Seq: "F3", Opens: feature.Leader}}},
		"which is not declared":              {keys: []feature.Key{{Card: "nowhere", Seq: "z", Run: "App.x()"}}},
		"opens the card gone, which is not":  {keys: []feature.Key{{Card: feature.Leader, Seq: "Shift+Z", Opens: "gone"}}},
		// what every card answers itself: q and Escape close it, Backspace goes back
		"the card leader's q is taken twice":      {keys: []feature.Key{{Card: feature.Leader, Seq: "q", Run: "App.x()"}}},
		"the card leader's Escape is taken twice": {keys: []feature.Key{{Card: feature.Leader, Seq: "F4", Also: []string{"Escape"}, Run: "App.x()"}}},
		"the card subCard's Backspace is taken twice": {cards: []feature.Card{{ID: "subCard", View: "SubCard", Back: feature.Leader}},
			keys: []feature.Key{{Card: feature.Leader, Seq: "Shift+Y", Opens: "subCard"}, {Card: "subCard", Seq: "Backspace", Run: "App.x()"}}},
		// a card's ID and View are QML names, and the ID is no other of main.qml's
		"needs a lower-camel ID":           {cards: []feature.Card{{ID: "agents-card", View: "AgentsCard"}}, keys: []feature.Key{{Seq: "F5", Opens: "agents-card"}}},
		"and an upper-camel View":          {cards: []feature.Card{{ID: "agentsCard", View: "agentsCard"}}, keys: []feature.Key{{Seq: "F5", Opens: "agentsCard"}}},
		"takes an id main.qml already has": {cards: []feature.Card{{ID: "help", View: "HelpCard"}}, keys: []feature.Key{{Seq: "F5", Opens: "help"}}},
		// Backspace goes where the card came from
		"whose Backspace goes back to the card leader's": {cards: []feature.Card{{ID: "subCard", View: "SubCard", Back: feature.Leader}},
			keys: []feature.Key{{Seq: "F6", Opens: "subCard"}}},
		"whose Backspace goes back to the Window's": {cards: []feature.Card{{ID: "subCard", View: "SubCard"}},
			keys: []feature.Key{{Card: feature.Leader, Seq: "Shift+Y", Opens: "subCard"}}},
		"goes back to the card missing, which is not declared": {cards: []feature.Card{{ID: "subCard", View: "SubCard", Back: "missing"}},
			keys: []feature.Key{{Card: feature.Leader, Seq: "Shift+Y", Opens: "subCard"}}},
		"subCard's Backspace is taken twice": {cards: []feature.Card{{ID: "subCard", View: "SubCard", Back: feature.Leader}},
			keys: []feature.Key{{Card: feature.Leader, Seq: "Shift+Y", Opens: "subCard"}, {Card: "subCard", Seq: "z", Also: []string{"Backspace"}, Run: "App.x()"}}},
		// a key runs exactly one of Run, Opens and Cmd; Cmd a built-in's or a feature's entry
		"the card leader's Shift+Z runs 2 of Run, Opens and Cmd":                                 {keys: []feature.Key{{Card: feature.Leader, Seq: "Shift+Z", Run: "App.x()", Cmd: "b.hello"}}},
		"the card leader's Shift+Z runs 0 of Run, Opens and Cmd":                                 {keys: []feature.Key{{Card: feature.Leader, Seq: "Shift+Z", Show: "Z"}}},
		"the card leader's Shift+Z runs no.such, which no command is":                            {keys: []feature.Key{{Card: feature.Leader, Seq: "Shift+Z", Cmd: "no.such"}}},
		"the card leader's Shift+Z runs lua.upper: a key runs a built-in or a feature's command": {keys: []feature.Key{{Card: feature.Leader, Seq: "Shift+Z", Cmd: "lua.upper"}}},
		"the Window's F7 runs plugin.tetris.new: a key runs a built-in":                          {keys: []feature.Key{{Seq: "F7", Cmd: "plugin.tetris.new"}}},
	} {
		f.fake = fake{name: "b"}
		if _, err := feature.NewRegistry(f); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q: %v", want, err)
		}
	}
	if _, err := feature.NewRegistry(&keyedFake{fake: fake{name: "b"}, keys: []feature.Key{{Card: feature.Leader, Seq: "Shift+X", Show: "X", Does: "mine", Run: "App.x()"}}}); err != nil {
		t.Errorf("a key of a feature's own: %v", err)
	}
}

type keyedFake struct {
	fake
	keys  []feature.Key
	cards []feature.Card
}

func (f *keyedFake) Keys() []feature.Key   { return f.keys }
func (f *keyedFake) Cards() []feature.Card { return f.cards }

// keyedCatFake is a feature with keys and catalog entries: its card's keys run its entries by id.
type keyedCatFake struct {
	keyedFake
	entries []feature.Entry
}

func (f *keyedCatFake) Catalog() []feature.Entry { return f.entries }

// TestAKeyRunsACatalogEntryByItsID (docs/decisions/plugins.md#keys-and-help-read-the-catalog): a
// feature's key with Cmd runs App.run with the id quoted, and its card names it by the entry's
// title when the key does not.
func TestAKeyRunsACatalogEntryByItsID(t *testing.T) {
	f := &keyedCatFake{keyedFake: keyedFake{fake: fake{name: "zz"},
		cards: []feature.Card{{ID: "zzCard", View: "ZzCard", Title: "SPC Z", Back: feature.Leader, Help: "SPC Z — ZZ"}},
		keys: []feature.Key{
			{Card: feature.Leader, Seq: "Shift+Z", Show: "Z", Does: "zz…", Opens: "zzCard"},
			{Card: "zzCard", Seq: "b", Show: "b", Cmd: "zz.send_buffer"},
			{Card: "zzCard", Seq: "f", Show: "f", Does: "its own words", Cmd: "zz.send_selection"},
		}},
		entries: []feature.Entry{{ID: "zz.send_buffer", Title: "send the buffer", Run: noRun}, {ID: "zz.send_selection", Title: "send the selection", Run: noRun}}}
	if _, err := feature.NewRegistry(f); err != nil {
		t.Fatal(err)
	}
	k := feature.KeyCatalog([]feature.Feature{f})
	if got := k.CardState()["App.zzCardText"]; got != "b  send the buffer  f  its own words" {
		t.Errorf("the card's text: %q", got)
	}
	c, _ := k.Card("zzCard")
	if q := feature.CardQML(c, k.On("zzCard")); !strings.Contains(q, `Shortcut { sequence: keyId("autodoc.zzCard.run.zz.send_buffer"); onActivated: { zzCard.close(); App.run("zz.send_buffer") } }`) || !binds(t, k, q, "b") {
		t.Errorf("the card's QML does not run the entry:\n%s", q)
	}
	if got := feature.Shortcuts([]feature.Key{{Seq: "F9", Cmd: `a.b"c`}}, "", ""); got != `Shortcut { sequence: keyId("autodoc.window.run.a.b\"c"); onActivated: App.run("a.b\"c") }`+"\n" {
		t.Errorf("an id is a QML string, quoted: %q", got)
	}
}

// TestAFeaturesKeyRunsItsEntryInTheProgram
// (docs/decisions/plugins.md#keys-and-help-read-the-catalog): in the running program, a feature's
// Window key with Cmd runs its entry, through App.run, on the attached editor; App.run of an id no
// entry has says so.
func TestAFeaturesKeyRunsItsEntryInTheProgram(t *testing.T) {
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	ran := make(chan *editor.EditorCore, 1)
	f := &keyedCatFake{keyedFake: keyedFake{fake: fake{name: "zz"}, keys: []feature.Key{{Seq: "F12", Show: "F12", Cmd: "zz.mark"}}},
		entries: []feature.Entry{{ID: "zz.mark", Title: "mark", Run: func(inv feature.Invocation) error { ran <- inv.Core; return nil }}}}
	h := newHost(NewSession(d.sock, nil), Options{seams: seamsFor(t)})
	h.moreFeatures = []feature.Feature{f}
	main, err := feature.KeyCatalog(h.features()).WithGenerated(string(layout))
	if err != nil {
		t.Fatal(err)
	}
	opt := Options{Layout: []byte(main)}
	s := decltest.RunWith(t, 100, 30, h.attach, h.options(opt)...)
	t.Cleanup(h.cancel)
	r := &running{h: h, s: s}
	r.connected(t)
	r.keys(t, tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: tuicore.KeyF12})
	select {
	case core := <-ran:
		if core != onLoop(r, func() *editor.EditorCore { return r.h.core }) {
			t.Fatal("the entry ran on another core than the attached editor's")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("F12 did not run zz.mark")
	}
	onLoop(r, func() error {
		return r.h.reg.Handlers["App.run"]([]qml.SpecValue{{Kind: qml.SpecValueString, Raw: "no.such"}})
	})
	r.waitNotice(t, "unknown: no.such")
}

// scopeBlocks are every pane's generated block, empty, as main.qml holds them.
func scopeBlocks() string {
	var b strings.Builder
	for _, s := range feature.KeyScopes {
		begin, end := feature.ScopeMarkers(s)
		b.WriteString(begin + end)
	}
	return b.String()
}

// TestAPanesKeysAreItsOwn: a key scoped to a pane is generated into that pane's FocusScope and not
// the Window's; / n N stay the Window's too, for where find does not reach, while d is the
// relations' alone. The check refuses a scoped key on a card, one of a pane main.qml does not
// scope, and a sequence a pane takes twice.
func TestAPanesKeysAreItsOwn(t *testing.T) {
	fs := newHost(NewSession("unused", nil), Options{}).features()
	k := feature.KeyCatalog(fs) // the find panes give the scopes their / n N
	finds := map[string]bool{}
	for _, f := range fs {
		if p, ok := f.(feature.Findable); ok {
			finds[p.FindPane().Scope] = true
		}
	}
	if err := k.Check(feature.MainIDs, nil); err != nil {
		t.Fatal(err)
	}
	main, err := k.WithGenerated(feature.KeysBegin + feature.KeysEnd + feature.CardsBegin + feature.CardsEnd + scopeBlocks())
	if err != nil {
		t.Fatal(err)
	}
	block := func(begin, end string) string {
		return main[strings.Index(main, begin)+len(begin) : strings.Index(main, end)]
	}
	window := block(feature.KeysBegin, feature.KeysEnd)
	for _, seq := range []string{"/", "n", "Shift+N"} {
		if !binds(t, k, window, seq) {
			t.Errorf("the Window lost %s, its fallback where find does not reach", seq)
		}
	}
	if binds(t, k, window, "d") {
		t.Error("d is still the Window's")
	}
	for _, s := range feature.KeyScopes {
		begin, end := feature.ScopeMarkers(s)
		got := block(begin, end)
		find := s.Indent + `Shortcut { sequence: keyId("autodoc.` + s.ID + `.openFind"); onActivated: App.openFind() }`
		if has := strings.Contains(got, find) && binds(t, k, got, "/"); has != finds[s.ID] {
			t.Errorf("the %s's keys hold /: %v, but a find pane scoped there: %v\n%s", s.ID, has, finds[s.ID], got)
		}
		if hasD := binds(t, k, got, "d"); hasD != (s.ID == "links" || s.ID == "todos") {
			t.Errorf("the %s's keys hold d: %v", s.ID, hasD)
		}
	}
	// the todos' keys are autofinder's, in its panel alone: its list's and its task buttons' blocks,
	// both of them every key (and its details pane, between them, none)
	todosBlocks := 0
	for _, s := range feature.KeyScopes {
		if s.ID != "todos" {
			continue
		}
		todosBlocks++
		todosBegin, todosEnd := feature.ScopeMarkers(s)
		todosKeys := block(todosBegin, todosEnd)
		for _, seq := range []string{"a", "d", "s", "i", "o", "Shift+R", "Shift+M", "Shift+L", "Shift+A", "Shift+S", "Shift+N", "Shift+O",
			"[", "]", "Backspace", "?", "1", "2", "3", "4", "5"} {
			if !binds(t, k, todosKeys, seq) {
				t.Errorf("the todos panel's %q block lacks %s:\n%s", s.Label, seq, todosKeys)
			}
		}
	}
	if todosBlocks != 2 {
		t.Errorf("the todos panel has %d blocks of keys, want 2: its list's and its task buttons'", todosBlocks)
	}
	for want, key := range map[string]feature.Key{
		"a card's keys are the card's":      {Card: feature.Leader, Scope: "page", Seq: "x", Run: "App.x()"},
		"which main.qml does not scope":     {Scope: "nowhere", Seq: "x", Run: "App.x()"},
		"the pane links's d is taken twice": {Scope: "links", Seq: "d", Run: "App.x()"},
		// key.Parse refuses the sequence, through commands
		"tui: the Window's Ctrl+: ": {Seq: "Ctrl+", Run: "App.x()"},
		// two arguments: no action names it, so no key command could
		`the Window's F9 runs "App.x(1, 2)", which names no action`: {Seq: "F9", Run: "App.x(1, 2)"},
	} {
		bad := feature.KeyCatalog(nil)
		bad.Keys = append(bad.Keys, key)
		if err := bad.Check(feature.MainIDs, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: err = %v, want %q", key, err, want)
		}
	}
	nameless := feature.KeyCatalog(nil)
	nameless.Cards = append(nameless.Cards, feature.Card{View: "Nameless"})
	if err := nameless.Check(feature.MainIDs, nil); err == nil || !strings.Contains(err.Error(), `the card "" (view "Nameless") needs a lower-camel ID`) {
		t.Errorf("a card with no ID: err = %v", err)
	}
}

// TestAKeysValueIsTheCatalogsKeys: the terminals' key sources before the program runs are the
// catalog's keys of the command, and none for an id it does not declare.
func TestAKeysValueIsTheCatalogsKeys(t *testing.T) {
	k := feature.KeyCatalog(nil)
	if got := k.KeysValue(feature.TerminalModeID); !slices.Equal(got, tuidecl.Keys(tuikey.MustParse("Ctrl+T"))) {
		t.Errorf("the mode key's value: %v, want Ctrl+T", got)
	}
	if got := k.KeysValue("autodoc.window.nothing"); got != nil {
		t.Errorf("an undeclared command's value: %v, want none", got)
	}
}

// TestTodosQuestionMarkOpensItsCardOfKeys: ? in the todos panel opens a card of its keys, the floating
// card SPC's is, by purpose (MOVE, TABS, TASK, STATUS, STORE); a key on it closes it and runs, and ? again
// closes it, as q and Esc do. No key on the card may take its ?, and < and > are no key of the panel.
func TestTodosQuestionMarkOpensItsCardOfKeys(t *testing.T) {
	fs := newHost(NewSession("unused", nil), Options{}).features()
	k := feature.KeyCatalog(fs)
	if err := k.Check(feature.MainIDs, nil); err != nil {
		t.Fatal(err)
	}
	c, ok := k.Card(todos.KeysCard)
	if !ok {
		t.Fatal("no todos card of keys")
	}
	opens := false
	for _, key := range k.In("todos") {
		if key.Seq == "?" && key.Opens == todos.KeysCard {
			opens = true
		}
		if key.Seq == "<" || key.Seq == ">" {
			t.Errorf("the todos panel still answers %s", key.Seq)
		}
	}
	if !opens {
		t.Error("? in the todos panel does not open its card")
	}
	text := k.CardText(c.Groups, k.On(todos.KeysCard))
	for _, want := range []string{"MOVE", "TABS", "TASK", "STATUS", "STORE", "Enter  open the task's file, or a month", "1–6  a tab",
		"[ ]  the tab before, after", "s  status…: move the task", "a  add a task", "A  assign it to an agent", "S  choose the store",
		"N  a new store", "O  load a store", "L  rename it (its label)", "R  refresh", "M  move the store"} {
		if !strings.Contains(text, want) {
			t.Errorf("the card lacks %q:\n%s", want, text)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if n := len([]rune(line)); n > 76 {
			t.Errorf("a line of %d cells: wider than the 80 × 20 screen's card\n%s", n, text)
		}
	}
	q := feature.CardQML(c, k.On(todos.KeysCard))
	for _, want := range []string{
		`Shortcut { sequence: "?"; onActivated: todoKeys.close() }`,
		`Shortcut { sequence: keyId("autodoc.todoKeys.todoChooseStatus"); onActivated: { todoKeys.close(); App.todoChooseStatus() } }`,
		`Shortcut { sequence: keyId("autodoc.todoKeys.todoTabAfter"); onActivated: { todoKeys.close(); App.todoTabAfter() } }`,
		`Shortcut { sequence: keyId("autodoc.todoKeys.todoToggleDetail"); onActivated: { todoKeys.close(); App.todoToggleDetail() } }`,
		`helpText: qsTrId("autodoc.card.todoKeys.keyhelp")`,
	} {
		if !strings.Contains(q, want) {
			t.Errorf("the card's QML lacks %q:\n%s", want, q)
		}
	}
	if help, want := feature.CardKeyHelp(c), "↑ ↓ or j k move · q closes the panel · a key runs its command · ?, q or Esc closes"; help != want {
		t.Errorf("the card's help line is %q, want %q", help, want)
	}
	for _, seq := range []string{"s", "]", "i", "o"} {
		if !binds(t, k, q, seq) {
			t.Errorf("the card's commands do not hold %s", seq)
		}
	}
	if lq, _ := k.Card(feature.Leader); strings.Contains(feature.CardQML(lq, k.On(feature.Leader)), "onActivated: leader.close() }") {
		t.Error("SPC's card, which has no Toggle, closes on a key of its own")
	}
	bad := k
	bad.Keys = append(slices.Clone(k.Keys), feature.Key{Card: todos.KeysCard, Seq: "?", Show: "?", Run: "App.x()"})
	if err := bad.Check(feature.MainIDs, nil); err == nil || !strings.Contains(err.Error(), "the card todoKeys's ? is taken twice") {
		t.Errorf("a card key on its Toggle: %v", err)
	}
}
