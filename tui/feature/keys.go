package feature

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	tuicore "github.com/yongjohnlee80/golib/tui"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
	tuikey "github.com/yongjohnlee80/golib/tui/key"
	"github.com/yongjohnlee80/golib/tui/keymap"
)

// KEYS — every key the Window answers, and every card of keys (SPC's, and a card a key on it
// opens), declared once. From this catalog come main.qml's Window shortcuts and its cards'
// declarations, each card's QML (views/<View>.qml), its text, and the cards as help shows them.
// The QML is generated: TestKeysAreGenerated fails when a file differs from the catalog, and
// `go test ./tui -run TestKeysAreGenerated -update` rewrites them. A feature adds keys and cards
// with the Keyed capability.
//
// A key runs exactly one thing: Run's QML, the card it Opens, or Cmd, a command catalog entry by its
// id (catalog.go), which runs as App.run("<id>") and is named on its card by the entry's title
// when the key says nothing itself. Cmd names a built-in or a feature's entry only: those are
// fixed when the registry is built, which checks every key, while Lua's and the plugins' come and
// go (a Lua command is keyed by autodoc.map, a plugin's on SPC p). The host's own keys below keep
// Run: every registry checks them, a test's of features alone too, where no built-in entry is.
//
// Every key is a golib key command (golib tui/keymap), so a user's keymap.xml can move it: its id is
// autodoc.<place>.<action> (commandID), its scope the Window's (keymap.Global), a card's or a pane's
// (autodoc.<card or pane>). The keys of one action in one place are one command: Space and
// Ctrl+Space both open SPC's card, autodoc.window.open.leader. The generated Shortcuts name their
// command by keyId, and a card or help names a key by its Show until a scheme moves it.

// Key is one key.
type Key struct {
	// Card is where it is answered: "" the Window itself, "leader" SPC's card, or the ID of a card a
	// key opens.
	Card string
	Seq  string   // the Shortcut's sequence: "Ctrl+G", "Shift+W", "`"
	Also []string // more sequences that do the same, shown nowhere: SPC SPC beside SPC /
	Show string   // how a card names it ("W"), or how help names a Window key ("Ctrl+h/j/k/l")
	Does string   // what it does, as its card says it; "" for a key no card lists
	Run  string   // the QML it runs: "App.openSearch()", "help.open()"
	// Opens is the card the key opens, in place of Run: its card closes and that one opens.
	Opens string
	// Cmd is a catalog entry's id, in place of Run and Opens: the key runs App.run("<id>"), and a
	// card names it by the entry's title when Does is "".
	Cmd string
	// Group is the heading its card lists it under, when the card has Groups: "FIND & OPEN".
	Group string
	// Scope is the pane it is live in, by that pane's FocusScope in main.qml (keyScopes): a key of
	// the Window's ("" Card) answered only while the keyboard is in it, and there before the
	// Window's own key of that sequence. "" is everywhere.
	Scope string
}

// place is where key is answered, as its command's id names it: "window", a card's id, or a pane's.
func (k Key) place() string {
	switch {
	case k.Card != "":
		return k.Card
	case k.Scope != "":
		return k.Scope
	}
	return "window"
}

// commandScope is key's command's scope: the Window's keys are keymap.Global's, a card's and a pane's
// their own, autodoc.<card or pane>, which the card's Dialog and the pane's holder name by keyScope.
func (k Key) commandScope() keymap.Scope {
	if k.Card == "" && k.Scope == "" {
		return keymap.Global
	}
	return keymap.Scope("autodoc." + k.place())
}

// runCall is a Run that names an action: App.openSearch(), App.movePane("h"), App.todosTab(0),
// help.open().
var runCall = regexp.MustCompile(`^(?:App\.)?([A-Za-z][A-Za-z0-9_.]*)\((?:"([^"]*)"|([0-9]+))?\)$`)

// action is what key runs, as its command id's last part: openSearch for App.openSearch(),
// movePane.h for App.movePane("h"), todosTab.0, help.open; open.<card> for the card it Opens, and
// run.<id> for the catalog entry Cmd runs. "" for a Run it cannot name, which check refuses.
func (k Key) action() string {
	switch {
	case k.Opens != "":
		return "open." + k.Opens
	case k.Cmd != "":
		return "run." + k.Cmd
	}
	m := runCall.FindStringSubmatch(k.Run)
	if m == nil {
		return ""
	}
	if arg := m[2] + m[3]; arg != "" {
		return m[1] + "." + arg
	}
	return m[1]
}

// commandID is key's command: autodoc.<place>.<action>, autodoc.window.save for the Window's Ctrl+S.
func (k Key) commandID() string { return "autodoc." + k.place() + "." + k.action() }

// keyScope is a pane whose keys are its own: a FocusScope in main.qml holding a generated block of
// them, at indent.
type keyScope struct {
	ID, Indent string
	// Label names the block in its markers, "<ID>'s" when empty. A scope's keys can go into more
	// than one block: the todos' are its list's and its task buttons', on either side of the
	// details pane, which must have none.
	Label string
}

// keyScopes are the panes with keys of their own: the page (the Editor's FocusScope), the todos'
// panel (its keys the todos feature's: its list's, and again its task buttons', never its details
// pane's), the explorer's two tabs (its tree's, and the relations' Links list's), and the GUI's
// HTML preview pane.
var KeyScopes = []keyScope{
	{ID: "page", Indent: "                    "}, {ID: "explorer", Indent: "                        "},
	{ID: "links", Indent: "                        "},
	{ID: "todos", Indent: "                    "}, {ID: "todos", Indent: "                    ", Label: "todos task buttons'"},
	{ID: "htmlPane", Indent: "        ", Label: "HTML preview's"},
}

// findKeys are / n N in each pane find searches that has keys of its own (FindPane.Scope), in the
// features' order (which is find's, the registry keeping it): the pane answers them itself (tui/find.go). The Window's own / n N answer everywhere else,
// saying where to put the keyboard.
func findKeys(fs []Feature) []Key {
	var out []Key
	for _, f := range fs {
		p, ok := f.(Findable)
		if !ok {
			continue
		}
		scope := p.FindPane().Scope
		if scope == "" {
			continue
		}
		out = append(out,
			Key{Scope: scope, Seq: "/", Show: "/", Run: "App.openFind()"},
			Key{Scope: scope, Seq: "n", Show: "n and N", Run: "App.findNext()"},
			Key{Scope: scope, Seq: "Shift+N", Show: "n and N", Run: "App.findPrevious()"})
	}
	return out
}

// scopedKeys are the other keys a pane answers itself: d in the Relations drawer shows the second
// ring, or hides it (tui/relations.go); b and q in the HTML preview pane are its buttons.
var scopedKeys = []Key{{Scope: "links", Seq: "d", Show: "d in the links", Run: "App.relationsDepth()"},
	// the HTML preview pane's buttons (tui/htmlpane.go): b opens its page in the browser, q closes it
	{Scope: "htmlPane", Seq: "b", Show: "b in the HTML preview", Run: "App.openPaneInBrowser()"},
	{Scope: "htmlPane", Seq: "q", Show: "q in the HTML preview", Run: "App.closeHTMLPane()"}}

// Card is a card of keys: a Dialog listing its keys, each closing the card before it runs.
type Card struct {
	ID    string // the Dialog's id, a lower-camel name no other id of main.qml has: "leader"
	View  string // its file and type, views/<View>.qml, an upper-camel name: "Leader"
	Title string // its frame's title: "SPC — commands"
	// Back is the card Backspace returns to, and the only card a key opening it may be on; "" for
	// a card the Window's keys open (SPC's).
	Back string
	// Help is how help heads the card's list: "THE LEADER CARD (…)".
	Help string
	// Groups are the headings its keys are listed under, a column of them each, left to right; a
	// key whose Group none is goes under MORE, last. nil lists the keys two a row, unheaded.
	Groups [][]string
	// Toggle, when set, is the sequence that opened the card, which closes it too, as q and Esc do:
	// "?" for the todos panel's.
	Toggle string
	// OwnQ is whether q is a key of the card's, so that Esc alone closes it.
	OwnQ bool
	// Note, when set, is the card's footer's first words: what its keys cannot say (the list's own
	// arrows, say).
	Note string
}

// Keyed is a feature with keys of its own, and cards of its own for keys to open.
type Keyed interface {
	Keys() []Key
	Cards() []Card
}

// leader is SPC's card: Space in Vim's Normal mode, Ctrl+Space in every editor mode.
const Leader = "leader"

// bufferCard is SPC b's card, the buffers': the Nth in the tabs' order, the buffers closed, back
// and the switch.
const BufferCard = "buffer"

// cards are the host's cards.
var Cards = []Card{{ID: Leader, View: "Leader", Title: "SPC — commands",
	Help: "THE LEADER CARD (Space in Normal mode, Ctrl+Space in every mode)", Groups: LeaderGroups},
	{ID: BufferCard, View: "BufferCard", Title: "SPC b — buffers", Back: Leader, Help: "THE BUFFER CARD (SPC b)"}}

// leaderGroups are SPC's card's columns. The card is to fit the smallest screen, main.qml's 80 × 20:
// its frame leaves the body 76 cells by 16 rows, which PANELS, the agents' three keys and HELP fill.
// MANAGE and WINDOW, the widest groups, share a column, with room below them for a feature's under MORE.
// cardBodyWidth is a card's body at its widest, in cells: main.qml's smallest screen, 80 × 20, less
// the card's frame.
const CardBodyWidth = 76

var LeaderGroups = [][]string{{groupFind, groupFile}, {groupPanels, GroupAgents, groupHelp}, {groupManage, GroupWindow}}

// windowKeys fire whichever widget has focus, when it leaves them. Space and Ctrl+h/j/k/l reach the
// Window from the page only in Vim's Normal mode: Insert mode, and the Text editor mode, type them.
var windowKeys = []Key{
	{Seq: "Space", Show: "Space", Opens: Leader},
	{Seq: "Ctrl+Space", Show: "Ctrl+Space", Opens: Leader}, // the leader in every editor mode
	{Seq: "Ctrl+H", Show: "Ctrl+h/j/k/l", Run: `App.movePane("h")`},
	{Seq: "Ctrl+J", Show: "Ctrl+h/j/k/l", Run: `App.movePane("j")`},
	{Seq: "Ctrl+K", Show: "Ctrl+h/j/k/l", Run: `App.movePane("k")`},
	{Seq: "Ctrl+L", Show: "Ctrl+h/j/k/l", Run: `App.movePane("l")`},
	{Seq: "Ctrl+S", Show: "Ctrl+S", Run: "App.save()"},
	{Seq: "Ctrl+N", Show: "Ctrl+N", Run: "App.newFile()"},
	// as vim's search; the Vim keyset takes Ctrl+F and Ctrl+B to page
	{Seq: "Ctrl+G", Show: "Ctrl+G", Run: "App.openSearch()"},
	// the command line in every editor mode, on : with Ctrl: the Text mode types :; a terminal sends
	// Ctrl+; only with kitty's keyboard protocol, so Search › Command line… is always there
	{Seq: "Ctrl+;", Show: "Ctrl+;", Run: "App.openCommandLine()"},
	// / n N in a pane find does not cover: where to put the keyboard (tui/find.go); in the panes it
	// covers, their own (findKeys) win
	{Seq: "/", Show: "/", Run: "App.openFind()"},
	{Seq: "n", Show: "n and N", Run: "App.findNext()"},
	{Seq: "Shift+N", Show: "n and N", Run: "App.findPrevious()"},
	{Seq: "Ctrl+W", Show: "Ctrl+W", Run: "App.pickWorkspace()"},
	{Seq: "Ctrl+Q", Show: "Ctrl+Q", Run: "App.quit()"},
	// the terminal's or the agents' panel maximized or restored, from inside it too (SPC z off it)
	{Seq: "F11", Show: "F11", Run: "App.maximizePanel()"},
	// the terminal's or the agents' next or previous tab, from inside it (Host.cyclePanelTab); the
	// TUI tells Ctrl+Tab from Tab only with kitty's keyboard protocol, elsewhere it is Tab
	{Seq: "Ctrl+Tab", Show: "Ctrl+Tab and Ctrl+Shift+Tab", Run: "App.nextPanelTab()"},
	{Seq: "Ctrl+Shift+Tab", Show: "Ctrl+Tab and Ctrl+Shift+Tab", Run: "App.previousPanelTab()"},
	// the widgets, one after another, the menu bar never among them (tui/widgets.go)
	{Seq: "F6", Show: "F6 and Shift+F6", Run: "App.cycleWidget()"},
	{Seq: "Shift+F6", Show: "F6 and Shift+F6", Run: "App.cycleWidgetBack()"},
	{Seq: "F1", Show: "F1", Run: "help.open()"},
	// the window's zoom (tui/fonts.go); nothing in a terminal
	{Seq: "Ctrl+=", Show: "Ctrl+= Ctrl+- Ctrl+0", Run: `App.zoomWindow("in")`},
	{Seq: "Ctrl+-", Show: "Ctrl+= Ctrl+- Ctrl+0", Run: `App.zoomWindow("out")`},
	{Seq: "Ctrl+0", Show: "Ctrl+= Ctrl+- Ctrl+0", Run: "App.setZoom(100)"},
	// the Vim keys' card, in Normal mode (the Text mode types it); ? again closes it
	{Seq: "?", Show: "?", Run: "App.toggleVimKeys()"},
}

// The headings of SPC's card, by purpose. A feature's key on SPC's card names one in Group, the
// agents' groupAgents, or lands under MORE.
const (
	groupFind   = "FIND & OPEN"
	groupFile   = "THIS FILE"
	groupPanels = "PANELS"
	GroupAgents = "AGENTS"
	groupHelp   = "HELP"
	groupManage = "MANAGE"
	GroupWindow = "WINDOW"
	GroupMore   = "MORE"
)

// leaderKeys are SPC's card's, by group, in the order each lists them.
var LeaderKeys = OnCard(Leader, slices.Concat(
	InGroup(groupFind, []Key{
		{Seq: "/", Also: []string{"Space"}, Show: "/", Does: "search (or SPC again)", Run: "App.openSearch()"},
		{Seq: "o", Show: "o", Does: "open a document", Run: "App.openPicker()"},
		{Seq: "f", Show: "f", Does: "open a file anywhere", Run: "App.openFileDialog()"},
		{Seq: "r", Show: "r", Does: "recent files", Run: "App.openRecent()"},
		{Seq: "j", Show: "j", Does: "go to link", Run: "App.followLink()"},
		{Seq: "b", Show: "b", Does: "buffers…", Opens: BufferCard},
		{Seq: "x", Show: "x", Does: "todos", Run: "App.openTodos()"},
	}),
	InGroup(groupFile, []Key{
		{Seq: "n", Show: "n", Does: "new file", Run: "App.newFile()"},
		{Seq: "Shift+O", Show: "O", Does: "the file's outline", Run: "App.openOutline()"},
		{Seq: "d", Show: "d", Does: "view the diagram", Run: "App.previewDiagram()"},
		{Seq: "Shift+H", Show: "H", Does: "preview HTML", Run: "App.previewHTML()"},
		{Seq: "Shift+M", Show: "M", Does: "the Mindmap", Run: "App.toggleMindmap()"},
	}),
	InGroup(groupPanels, []Key{
		{Seq: "e", Show: "e", Does: "the explorer", Run: "App.toggleExplorer()"},
		{Seq: "l", Show: "l", Does: "the links", Run: "App.toggleRelations()"},
		{Seq: "`", Show: "`", Does: "the terminal", Run: "App.toggleTerminal()"},
		{Seq: "z", Show: "z", Does: "maximize panel", Run: "App.maximizePanel()"},
		{Seq: "h", Show: "h", Does: "notifications", Run: "App.openNotices()"},
	}),
	// the agents' are their feature's (tui/agents/agenttabs.go): a program without agents shows none
	InGroup(groupHelp, []Key{
		{Seq: "?", Show: "?", Does: "help", Run: "help.open()"},
		{Seq: "Shift+A", Show: "A", Does: "about", Run: "about.open()"},
		{Seq: "Shift+Q", Show: "Q", Does: "quit", Run: "App.quit()"},
	}),
	InGroup(groupManage, []Key{
		{Seq: "w", Show: "w", Does: "switch workspace", Run: "App.pickWorkspace()"},
		{Seq: "Shift+W", Show: "W", Does: "manage workspaces", Run: "App.manageWorkspaces()"},
		{Seq: "Shift+S", Show: "S", Does: "sessions", Run: "App.openSessions()"},
		{Seq: "s", Show: "s", Does: "search models", Run: "App.openAIModels()"},
		{Seq: ",", Show: ",", Does: "editor preferences", Run: "App.openPrefs()"},
		{Seq: "k", Show: "k", Does: "the editor mode (Vim, Text)", Run: "App.toggleKeymap()"},
	}),
	InGroup(GroupWindow, []Key{
		{Seq: "m", Show: "m", Does: "show/focus or hide the menu", Run: "App.leaderMenuBar()"},
		{Seq: "Tab", Show: "Tab", Does: "go to a widget", Run: "App.openWidgets()"},
		{Seq: ".", Show: ".", Does: "the right-click menu", Run: "App.openContextMenu()"},
		{Seq: "t", Show: "t", Does: "the status line", Run: "App.toggleStatusLine()"},
		{Seq: "Shift+L", Show: "L", Does: "arrange a panel", Run: "App.arrangePanel()"},
		// SPC p is the plugins' (tui/pluginfeature.go: Keys)
	}),
))

// bufferKeys are SPC b's card's: 1 to 9, then 0, show the 1st to the 10th buffer in the tabs'
// order; d closes the shown one, s switches buffer, r and l close the buffers to its right and left
// (tui/buffertabs.go: closeBeside), and b goes back. Each runs the App.* twin of a catalog entry
// (tui/builtins.go), as SPC's keys do. Listed two a row: the slots, then d s, r l, b.
var bufferKeys = OnCard(BufferCard, slices.Concat(bufferSlotKeys(), []Key{
	{Seq: "d", Show: "d", Does: "close the buffer", Run: "App.closeBuffer()"},
	{Seq: "s", Show: "s", Does: "switch buffer", Run: "App.openBuffers()"},
	{Seq: "r", Show: "r", Does: "close the buffers to the right", Run: "App.closeBuffersRight()"},
	{Seq: "l", Show: "l", Does: "close the buffers to the left", Run: "App.closeBuffersLeft()"},
	{Seq: "b", Show: "b", Does: "back", Run: "App.goBack()"},
}))

// bufferSlots is how many buffers the slot keys reach: 1 to 9, and 0 the 10th.
const BufferSlots = 10

// bufferSlotKeys are the slot keys: n shows the nth buffer, 0 the 10th.
func bufferSlotKeys() []Key {
	out := make([]Key, BufferSlots)
	for n := 1; n <= BufferSlots; n++ {
		k := strconv.Itoa(n % BufferSlots)
		out[n-1] = Key{Seq: k, Show: k, Does: BufferSlotTitle(n), Run: BufferSlotRun(n)}
	}
	return out
}

// bufferSlotTitle is what the slot key of the nth buffer does, as its card and the catalog say it.
func BufferSlotTitle(n int) string { return "show the " + ordinal(n) + " buffer" }

// bufferSlotRun is the QML showing the nth buffer: App.showBufferAt(3).
func BufferSlotRun(n int) string { return "App.showBufferAt(" + strconv.Itoa(n) + ")" }

// ordinal is n as English counts it: 1st, 2nd, 3rd, 4th … 11th, 12th, 13th … 21st.
func ordinal(n int) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return strconv.Itoa(n) + suffix
}

// inGroup is keys, each under group.
func InGroup(group string, keys []Key) []Key {
	for i := range keys {
		keys[i].Group = group
	}
	return keys
}

// onCard is keys, each on card.
func OnCard(card string, keys []Key) []Key {
	for i := range keys {
		keys[i].Card = card
	}
	return keys
}

// keyset is the catalog: every card, and every key, the host's first and then each feature's.
type Keyset struct {
	Cards []Card
	Keys  []Key
	// tr is a key's or a card's English in the UI's language (Host.trOr); nil keeps English: the
	// generated files, and help before the program
	Tr func(id, english string) string
	// live is the App's key map, which a card and help name keys by (shown): nil, before the
	// program runs, names every key by its Show.
	Live *keymap.Map
	// panelKeys: the panel moves (App.movePane's keys) are the terminals' host keys too, the
	// preference tui.terminal.panel_keys (tui/terminal.go)
	PanelKeys bool
}

// shown is how a card or help names key: its Show (its Seq when it has none) while its command holds
// the keys it is declared with, else the keys the user's scheme gave it, "unbound" for none.
func (k Keyset) Shown(key Key) string {
	show := key.Show
	if show == "" {
		show = key.Seq
	}
	id := key.commandID()
	cmd, ok := k.Live.Command(id)
	if !ok || k.Live.SourceOf(id).Kind == keymap.FromDefault {
		if ShowWords.MatchString(show) {
			return k.Text(ShowPrefix, show)
		}
		return show
	}
	return SeqNames(k.Live.KeysOf(cmd))
}

// showWords finds a Show that says words ("n and N", "d in the links"), which help shows in the
// UI's language, by its catalog id, showPrefix and slugOf(Show); one that only names keys
// ("Ctrl+h/j/k/l") reads alike in every language.
var ShowWords = regexp.MustCompile(`\b[a-z]{2,}\b`)

// showPrefix is a worded Show's catalog id prefix.
const ShowPrefix = "autodoc.key.show."

// seqNames names keys as a card lists them, "unbound" for none.
func SeqNames(keys []tuikey.Seq) string {
	if len(keys) == 0 {
		return "unbound"
	}
	names := make([]string, len(keys))
	for i, s := range keys {
		names[i] = s.String()
	}
	return strings.Join(names, " ")
}

// helpMoved is help's list of the keys the user's scheme moved, each command's id, its keys now and
// where the scheme says so: "" while it moves none.
func (k Keyset) HelpMoved() string {
	var lines []string
	for _, scope := range k.Live.Scopes() {
		for _, b := range k.Live.Bindings(scope) {
			if b.Source.Kind != keymap.FromScheme {
				continue
			}
			lines = append(lines, fmt.Sprintf("  %-34s %s  (%s, line %d)", b.Command.ID, SeqNames(b.Keys), b.Source.File, b.Source.Line))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	slices.Sort(lines)
	return "YOUR KEYS (keymap.xml beside config.toml)\n" + strings.Join(lines, "\n")
}

// keyCatalog is the catalog with every feature's keys and cards after the host's. A key running a
// catalog entry that says nothing itself is named by the entry's title.
func KeyCatalog(fs []Feature) Keyset {
	k := Keyset{Cards: slices.Clone(Cards), Keys: slices.Concat(windowKeys, findKeys(fs), scopedKeys, LeaderKeys, bufferKeys)}
	titles := map[string]string{}
	for _, f := range fs {
		if kf, ok := f.(Keyed); ok {
			k.Cards, k.Keys = append(k.Cards, kf.Cards()...), append(k.Keys, kf.Keys()...)
		}
		if c, ok := f.(Cataloged); ok {
			for _, e := range c.Catalog() {
				titles[e.ID] = e.Title
			}
		}
	}
	for i, key := range k.Keys {
		if key.Cmd != "" && key.Does == "" && key.Card != "" {
			k.Keys[i].Does = titles[key.Cmd]
		}
	}
	return k
}

// dialogCommands are the keys of AutoDoc's hand-written dialogs, which name them by keyId in their
// QML: Arrange's steps (views/Arrange.qml), a picker's parts (dialogs/Picker.qml), and the Go-to
// picker's next and previous (dialogs/GoPick.qml). Each dialog's keyScope is its ids' scope.
var dialogCommands = []keymap.Command{
	dialogCommand("autodoc.arrange.left", "H", "Left"),
	dialogCommand("autodoc.arrange.right", "L", "Right"),
	dialogCommand("autodoc.arrange.up", "K", "Up"),
	dialogCommand("autodoc.arrange.down", "J", "Down"),
	dialogCommand("autodoc.arrange.narrower", "Shift+H", "Shift+Left"),
	dialogCommand("autodoc.arrange.wider", "Shift+L", "Shift+Right"),
	dialogCommand("autodoc.arrange.shorter", "Shift+K", "Shift+Up"),
	dialogCommand("autodoc.arrange.taller", "Shift+J", "Shift+Down"),
	dialogCommand("autodoc.arrange.keep", "Return"),
	dialogCommand("autodoc.picker.field", "Ctrl+K"),
	dialogCommand("autodoc.picker.list", "Ctrl+J", "Ctrl+H"), // from the field, and back from the preview
	dialogCommand("autodoc.picker.preview", "Ctrl+L"),
	dialogCommand("autodoc.goPick.next", "Tab"),
	dialogCommand("autodoc.goPick.previous", "Shift+Tab"),
	// a terminal's and an agent's input and Normal mode, toggled (their modeKey, App.terminalModeKey):
	// it has no Shortcut, the terminal reads it before its program does
	dialogCommand(TerminalModeID, "Ctrl+T"),
	// kept from a terminal's or an agent's program (their hostKeys, App.terminalHostKeys): an agent CLI
	// suspends itself on Ctrl+Z, and with no shell to fg it its tab would be dead. It has no Shortcut,
	// so the key reaches neither the program nor anything else; panel.resume sends a SIGCONT
	dialogCommand(suspendID, "Ctrl+Z"),
}

// terminalModeID is the terminals' mode key's command; MaximizeID the Window's maximize, whose keys a
// terminal keeps from its program (hostKeys, App.terminalHostKeys) so they reach the Window, and a
// protocol-12 card that lists maximize leaves to it (CardHostKeys); suspendID the keys a terminal
// keeps from its program and that go nowhere (Ctrl+Z).
const (
	TerminalModeID = "autodoc.terminal.mode"
	MaximizeID     = "autodoc.window.maximizePanel"
	suspendID      = "autodoc.terminal.suspend"
)

// cycleWidgetIDs are F6's and Shift+F6's commands: the keyboard to the next and previous widget,
// which a protocol-12 card leaves to the Window (CardHostKeys).
var cycleWidgetIDs = []string{"autodoc.window.cycleWidget", "autodoc.window.cycleWidgetBack"}

// CardHostKeys are the keys a protocol-12 card leaves to the Window, as the map binds them now: F6
// and Shift+F6's always, so the keyboard can leave the card; maximize's when the card lists it, so
// F11 maximizes its panel. A moved binding moves what the card declines.
func (k Keyset) CardHostKeys(maximize bool) tuidecl.Keys {
	var out tuidecl.Keys
	for _, id := range cycleWidgetIDs {
		out = append(out, k.KeysValue(id)...)
	}
	if maximize {
		out = append(out, k.KeysValue(MaximizeID)...)
	}
	return out
}

// panelTabIDs are Ctrl+Tab's and Ctrl+Shift+Tab's commands (windowKeys): a terminal keeps their keys
// from its program always, as it keeps maximize's, so they move between its panel's tabs.
var panelTabIDs = []string{"autodoc.window.nextPanelTab", "autodoc.window.previousPanelTab"}

// keysValue is the keys the App's map gives command id, as a terminal's hostKeys and modeKey take
// them: each one key, never split, so the comma key is one too (tuidecl.Keys). The declared keys
// before the program runs; none when a scheme unbinds them.
func (k Keyset) KeysValue(id string) tuidecl.Keys {
	cmds, _ := k.Commands()
	i := slices.IndexFunc(cmds, func(c keymap.Command) bool { return c.ID == id })
	if i < 0 {
		return nil
	}
	if k.Live != nil {
		return tuidecl.Keys(k.Live.KeysOf(cmds[i]))
	}
	return tuidecl.Keys(slices.Clone(cmds[i].Keys))
}

// movePaneIDs are App.movePane's commands, one per direction (windowKeys).
var movePaneIDs = []string{"autodoc.window.movePane.h", "autodoc.window.movePane.j", "autodoc.window.movePane.k", "autodoc.window.movePane.l"}

// terminalKeys are the terminals' key sources, as the map binds them now: maximize's, suspend's and
// the tab keys' always, and with panelKeys the panel moves too, so a moved binding moves what the
// programs lose.
func (k Keyset) TerminalKeys() map[string]any {
	host := tuidecl.Keys(slices.Concat(k.KeysValue(MaximizeID), k.KeysValue(suspendID))) // a copy: never the map's own slices
	for _, id := range panelTabIDs {
		host = append(host, k.KeysValue(id)...)
	}
	if k.PanelKeys {
		for _, id := range movePaneIDs {
			host = append(host, k.KeysValue(id)...)
		}
	}
	return map[string]any{"App.terminalHostKeys": host, "App.terminalModeKey": k.KeysValue(TerminalModeID)}
}

// dialogCommand declares one: its scope is its id less the last part.
func dialogCommand(id string, keys ...string) keymap.Command {
	return keymap.Command{ID: id, Scope: keymap.Scope(id[:strings.LastIndex(id, ".")]), Keys: tuikey.MustParse(keys...)}
}

// commands are the catalog's key commands, in its order: one per action and place, its keys every
// sequence the catalog gives it (Seq, then Also), each once; then the hand-written dialogs'. A sequence
// key.Parse refuses is an error, as check reports.
func (k Keyset) Commands() ([]keymap.Command, error) {
	var out []keymap.Command
	var errs []error
	at := map[string]int{}
	for _, kk := range k.Keys {
		id := kk.commandID()
		i, ok := at[id]
		if !ok {
			i = len(out)
			at[id] = i
			out = append(out, keymap.Command{ID: id, Scope: kk.commandScope(), Text: kk.Does})
		}
		for _, s := range append([]string{kk.Seq}, kk.Also...) {
			seq, err := tuikey.Parse(s)
			if err != nil {
				errs = append(errs, fmt.Errorf("tui: %s %s: %w", placeName(kk.Card), s, err))
				continue
			}
			if !slices.Contains(out[i].Keys, seq) {
				out[i].Keys = append(out[i].Keys, seq)
			}
		}
	}
	return append(out, dialogCommands...), errors.Join(errs...)
}

// on are the keys on card ("" the Window's own, everywhere).
func (k Keyset) On(card string) []Key {
	var out []Key
	for _, key := range k.Keys {
		if key.Card == card && key.Scope == "" {
			out = append(out, key)
		}
	}
	return out
}

// in are the keys of the pane scope.
func (k Keyset) In(scope string) []Key {
	var out []Key
	for _, key := range k.Keys {
		if key.Scope == scope {
			out = append(out, key)
		}
	}
	return out
}

// card is the card of id.
func (k Keyset) Card(id string) (Card, bool) {
	i := slices.IndexFunc(k.Cards, func(c Card) bool { return c.ID == id })
	if i < 0 {
		return Card{}, false
	}
	return k.Cards[i], true
}

// reserved are the sequences every card answers itself: q and Escape close it.
var reserved = []string{"q", "Escape"}

// check refuses:
//   - a card declared twice, whose ID or View is no identifier, or whose ID is one of taken (the
//     other ids of main.qml);
//   - a key on, or opening, a card that is not declared, and a card nothing opens;
//   - a key opening a card from anywhere but the card's Back (the Window, for a card with none), so
//     Backspace goes back where the card came from;
//   - a sequence two keys of one place take, or one a card answers itself: q, Escape, Backspace
//     on a card with a Back, and its Toggle;
//   - a key running none, or more than one, of Run, Opens and Cmd; and a Cmd that is no built-in or
//     feature's entry of cat.
func (k Keyset) Check(taken map[string]bool, cat *Catalog) error {
	var errs []error
	opened := map[string]bool{}
	for i, c := range k.Cards {
		switch {
		case slices.ContainsFunc(k.Cards[:i], func(d Card) bool { return d.ID == c.ID || d.View == c.View }):
			errs = append(errs, fmt.Errorf("tui: the card %s is declared twice", c.ID))
		case !identifier(c.ID, false) || !identifier(c.View, true):
			errs = append(errs, fmt.Errorf("tui: the card %q (view %q) needs a lower-camel ID and an upper-camel View", c.ID, c.View))
		case taken[c.ID]:
			errs = append(errs, fmt.Errorf("tui: the card %s takes an id main.qml already has", c.ID))
		case c.Back != "" && !slices.ContainsFunc(k.Cards, func(d Card) bool { return d.ID == c.Back }):
			errs = append(errs, fmt.Errorf("tui: the card %s goes back to the card %s, which is not declared", c.ID, c.Back))
		}
	}
	for _, key := range k.Keys {
		if key.Run != "" && key.action() == "" {
			errs = append(errs, fmt.Errorf("tui: %s %s runs %q, which names no action for its key command: a call of App or of an id, with no argument or one literal", placeName(key.Card), key.Seq, key.Run))
		}
		if n := len(slices.DeleteFunc([]string{key.Run, key.Opens, key.Cmd}, func(s string) bool { return s == "" })); n != 1 {
			errs = append(errs, fmt.Errorf("tui: %s %s runs %d of Run, Opens and Cmd: a key runs exactly one", placeName(key.Card), key.Seq, n))
		}
		switch {
		case key.Cmd == "":
		case strings.HasPrefix(key.Cmd, "lua.") || strings.HasPrefix(key.Cmd, "plugin."):
			errs = append(errs, fmt.Errorf("tui: %s %s runs %s: a key runs a built-in or a feature's command, never Lua's or a plugin's", placeName(key.Card), key.Seq, key.Cmd))
		case cat.Lookup(key.Cmd) == nil:
			errs = append(errs, fmt.Errorf("tui: %s %s runs %s, which no command is", placeName(key.Card), key.Seq, key.Cmd))
		}
		if _, ok := k.Card(key.Card); key.Card != "" && !ok {
			errs = append(errs, fmt.Errorf("tui: %s is on the card %s, which is not declared", key.Seq, key.Card))
		}
		switch {
		case key.Scope == "":
		case key.Card != "":
			errs = append(errs, fmt.Errorf("tui: %s on the card %s names the pane %s: a card's keys are the card's", key.Seq, key.Card, key.Scope))
		case !slices.ContainsFunc(KeyScopes, func(s keyScope) bool { return s.ID == key.Scope }):
			errs = append(errs, fmt.Errorf("tui: %s is the pane %s's, which main.qml does not scope", key.Seq, key.Scope))
		}
		if key.Opens != "" {
			c, ok := k.Card(key.Opens)
			switch {
			case !ok:
				errs = append(errs, fmt.Errorf("tui: %s opens the card %s, which is not declared", key.Seq, key.Opens))
			case key.Card != c.Back:
				errs = append(errs, fmt.Errorf("tui: %s on %s opens the card %s, whose Backspace goes back to %s", key.Seq, placeName(key.Card), c.ID, placeName(c.Back)))
			}
			opened[key.Opens] = true
		}
	}
	for _, c := range k.Cards {
		if !opened[c.ID] {
			errs = append(errs, fmt.Errorf("tui: no key opens the card %s", c.ID))
		}
	}
	if _, err := k.Commands(); err != nil {
		errs = append(errs, err)
	}
	for _, place := range append([]string{""}, cardIDs(k.Cards)...) {
		seen := map[string]bool{}
		if c, ok := k.Card(place); ok {
			for _, s := range reserved {
				seen[s] = s != "q" || !c.OwnQ
			}
			if c.Back != "" {
				seen["Backspace"] = true
			}
			if c.Toggle != "" {
				seen[c.Toggle] = true
			}
		}
		for _, key := range k.On(place) {
			for _, s := range append([]string{key.Seq}, key.Also...) {
				if seen[s] {
					errs = append(errs, fmt.Errorf("tui: %s %s is taken twice", placeName(place), s))
				}
				seen[s] = true
			}
		}
	}
	for _, scope := range KeyScopes {
		seen := map[string]bool{}
		for _, key := range k.In(scope.ID) {
			for _, s := range append([]string{key.Seq}, key.Also...) {
				if seen[s] {
					errs = append(errs, fmt.Errorf("tui: the pane %s's %s is taken twice", scope.ID, s))
				}
				seen[s] = true
			}
		}
	}
	return errors.Join(errs...)
}

func cardIDs(cs []Card) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.ID
	}
	return out
}

// identifier reports whether s is a QML identifier of one word, lower-camel ("agentsCard") or
// upper-camel ("AgentsCard").
func identifier(s string, upper bool) bool {
	if s == "" {
		return false
	}
	if first := s[0]; upper && !(first >= 'A' && first <= 'Z') || !upper && !(first >= 'a' && first <= 'z') {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// mainIDs are the ids main.qml declares outside its generated cards: a card may take none of them.
// The host reads them from its embedded main.qml as the package starts (tui/featurehost.go).
var MainIDs map[string]bool

// placeName is how a refusal names where a key is answered.
func placeName(card string) string {
	if card == "" {
		return "the Window's"
	}
	return "the card " + card + "'s"
}

// cardText is a card's body, its keys in the catalog's order, each named as shown says. With groups, each key is under its
// heading, the headings in columns side by side, a blank line between two of a column: SPC's
// card holds too many keys for two a row to fit the screen once headed. With none, two commands a
// row, the second column aligned.
func (k Keyset) CardText(groups [][]string, keys []Key) string {
	var listed []Key
	for _, key := range keys {
		if key.Does != "" {
			listed = append(listed, key)
		}
	}
	if groups == nil {
		cols := make([][]string, 2)
		for i, key := range listed {
			cols[i%2] = append(cols[i%2], k.Shown(key)+"  "+k.Text("autodoc.key.", key.Does))
		}
		return SideBySide(cols)
	}
	headed := map[string]bool{}
	for _, g := range slices.Concat(groups...) {
		headed[g] = true
	}
	under := map[string][]string{}
	for _, key := range listed {
		g := key.Group
		if !headed[g] {
			g = GroupMore
		}
		under[g] = append(under[g], k.Shown(key)+"  "+k.Text("autodoc.key.", key.Does))
	}
	cols := make([][]string, len(groups))
	for i, col := range groups {
		if i == len(groups)-1 {
			col = append(slices.Clone(col), GroupMore) // a key in no group of the card's is still listed
		}
		for _, g := range col {
			if len(under[g]) == 0 {
				continue
			}
			if len(cols[i]) > 0 {
				cols[i] = append(cols[i], "")
			}
			cols[i] = append(append(cols[i], k.Text("autodoc.card.group.", g)), under[g]...)
		}
	}
	return SideBySide(cols)
}

// sideBySide is cols as text, row by row, each column starting two cells after the widest line of
// the one before it. An empty column takes no room.
func SideBySide(cols [][]string) string {
	cols = slices.DeleteFunc(slices.Clone(cols), func(c []string) bool { return len(c) == 0 })
	rows := 0
	widths := make([]int, len(cols))
	for i, c := range cols {
		rows = max(rows, len(c))
		for _, line := range c {
			widths[i] = max(widths[i], tuicore.StringWidth(line)) // cells: a CJK character is two
		}
	}
	lines := make([]string, rows)
	for r := range lines {
		var b strings.Builder
		for i, c := range cols {
			cell := ""
			if r < len(c) {
				cell = c[r]
			}
			b.WriteString(cell)
			if i < len(cols)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]+2-tuicore.StringWidth(cell)))
			}
		}
		lines[r] = strings.TrimRight(b.String(), " ")
	}
	return strings.Join(lines, "\n")
}

// text is s, a key's or a card's English, in the UI's language: by its catalog id, prefix and slugOf(s).
func (k Keyset) Text(prefix, s string) string { return k.TextID(prefix+SlugOf(s), s) }

// textID is s, English, as the catalog's id says it in the UI's language.
func (k Keyset) TextID(id, s string) string {
	if k.Tr == nil || s == "" {
		return s
	}
	return k.Tr(id, s)
}

// textSource is the App.* source a card's body is: App.leaderText for SPC's.
func TextSource(card string) string { return "App." + card + "Text" }

// cardState is every card's body, as the document reads it.
func (k Keyset) CardState() map[string]any {
	m := k.TerminalKeys()
	for _, c := range k.Cards {
		m[TextSource(c.ID)] = k.CardText(c.Groups, k.On(c.ID))
	}
	return m
}

// helpCards is every card as help lists it, under its heading.
func (k Keyset) HelpCards() string {
	var parts []string
	for _, c := range k.Cards {
		parts = append(parts, k.TextID("autodoc.card."+c.ID+".help", c.Help)+"\n  "+strings.ReplaceAll(k.CardText(c.Groups, k.On(c.ID)), "\n", "\n  "))
	}
	return strings.Join(parts, "\n\n")
}

// shortcuts are the QML Shortcuts for keys, indented, one per command, which names its keys by keyId:
// each closes the card it is on first, when close names it; a key that opens a card opens it.
func Shortcuts(keys []Key, indent, close string) string {
	var b strings.Builder
	seen := map[string]bool{}
	for _, k := range keys {
		id := k.commandID()
		if seen[id] {
			continue // another key of this command: the command binds them all
		}
		seen[id] = true
		run := k.Run
		switch {
		case k.Opens != "":
			run = k.Opens + ".open()"
		case k.Cmd != "":
			run = "App.run(" + strconv.Quote(k.Cmd) + ")"
		}
		if close != "" {
			run = "{ " + close + ".close(); " + run + " }"
		}
		fmt.Fprintf(&b, "%sShortcut { sequence: keyId(%q); onActivated: %s }\n", indent, id, run)
	}
	return b.String()
}

// The generated blocks of main.qml.
const (
	KeysBegin  = "    // ---- the Window's keys: generated from tui/feature/keys.go (go test ./tui -run TestKeysAreGenerated -update) ----\n"
	KeysEnd    = "    // ---- end of the generated keys ----\n"
	CardsBegin = "    // ---- the cards of keys: generated from tui/feature/keys.go (go test ./tui -run TestKeysAreGenerated -update) ----\n"
	CardsEnd   = "    // ---- end of the generated cards ----\n"
)

// scopeMarkers are the lines around a pane's generated keys, inside its FocusScope.
func ScopeMarkers(s keyScope) (begin, end string) {
	label := s.Label
	if label == "" {
		label = s.ID + "'s"
	}
	return s.Indent + "// ---- the " + label + " keys: generated from tui/feature/keys.go (go test ./tui -run TestKeysAreGenerated -update) ----\n",
		s.Indent + "// ---- end of the " + label + " keys ----\n"
}

// cardKeyHelp is card c's help line, in English: what its keys do, and how it closes. The card's
// QML names it by its id (autodoc.card.<id>.keyhelp), one sentence in each language.
func CardKeyHelp(c Card) string {
	closes := "q or Esc closes"
	if c.Toggle != "" {
		closes = c.Toggle + ", q or Esc closes"
	}
	if c.OwnQ {
		closes = "Esc closes"
	}
	help := "a key runs its command · " + closes
	if c.Back != "" {
		help = "a key runs its command · Backspace goes back · " + closes
	}
	if c.Note != "" {
		help = c.Note + " · " + help
	}
	return help
}

// cardQML is views/<View>.qml for card c and its keys.
func CardQML(c Card, keys []Key) string {
	back := ""
	if c.Back != "" {
		back = fmt.Sprintf("    Shortcut { sequence: \"Backspace\"; onActivated: { %s.close(); %s.open() } }\n", c.ID, c.Back)
	}
	if c.Toggle != "" {
		back += fmt.Sprintf("    Shortcut { sequence: %q; onActivated: %s.close() }\n", c.Toggle, c.ID)
	}
	return `// ` + c.View + `.qml — a card of keys, as AutoDB's: every command here, by key. GENERATED from
// tui/feature/keys.go (go test ./tui -run TestKeysAreGenerated -update): edit the catalog there, not this
// file. The rows are TEXT, not a list: a list takes the keyboard and eats letters that are keys
// here. With nothing focusable in it, every key reaches the dialog's Shortcuts, one a command, and
// each closes the card before its command runs, so what the command opens is not under it. Esc
// closes it.
Dialog {
    id: ` + c.ID + `
    closeOnQ: ` + strconv.FormatBool(!c.OwnQ) + `
    keyScope: ` + strconv.Quote("autodoc."+c.ID) + `
    title: qsTrId(` + strconv.Quote("autodoc.card."+c.ID+".title") + `)
    dim: false
    helpText: qsTrId(` + strconv.Quote("autodoc.card."+c.ID+".keyhelp") + `)
    Text { text: ` + TextSource(c.ID) + `; wrapMode: Tui.WordWrap } // WordWrap keeps its lines: NoWrap is one
` + back + Shortcuts(keys, "    ", c.ID) + "}\n"
}

// withGenerated is main.qml with its generated blocks replaced by the catalog's.
func (k Keyset) WithGenerated(mainQML string) (string, error) {
	var decls strings.Builder
	for _, c := range k.Cards {
		fmt.Fprintf(&decls, "    %s { id: %s }\n", c.View, c.ID)
	}
	out, err := ReplaceBlock(mainQML, KeysBegin, KeysEnd, Shortcuts(k.On(""), "    ", ""))
	if err != nil {
		return "", err
	}
	for _, scope := range KeyScopes {
		begin, end := ScopeMarkers(scope)
		if out, err = ReplaceBlock(out, begin, end, Shortcuts(k.In(scope.ID), scope.Indent, "")); err != nil {
			return "", err
		}
	}
	return ReplaceBlock(out, CardsBegin, CardsEnd, decls.String())
}

// replaceBlock is s with what lies between begin and end replaced by body.
func ReplaceBlock(s, begin, end, body string) (string, error) {
	a := strings.Index(s, begin)
	b := strings.Index(s, end)
	if a < 0 || b < a {
		return "", fmt.Errorf("tui: main.qml lacks the markers %q", strings.TrimSpace(begin))
	}
	return s[:a+len(begin)] + body + s[b:], nil
}

// slugOf is s as an id's last part: its words, lower-case, joined by "_", at most 48 bytes.
func SlugOf(s string) string {
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	out := strings.Join(words, "_")
	if len(out) > 48 {
		out = strings.Trim(out[:48], "_")
	}
	return cmp.Or(out, "text")
}
