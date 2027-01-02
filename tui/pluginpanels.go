package tui

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"

	tuicore "github.com/yongjohnlee80/golib/tui"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"

	"github.com/yongjohnlee80/autodoc/core/manifests"
	"github.com/yongjohnlee80/autodoc/plugin"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// CARD PANELS — a card plugin (a dialog with [dialog] modal = false) is a docked panel of its own,
// as the results panel is: it opens at the edge its placement names, moves and resizes as every
// panel does (Alt/Option-left drag, Alt/Option-right drag, in the GUI a plain drag of its frame,
// Go › Arrange panel), and keeps its size and its floating rectangle in the preferences under its
// panel's id (tui.card_<name>.*).
//
// A card's panel is a window of the tile manager too, as the static panels are (tilelayout.go): it
// floats until the user tiles it from its right-click menu's Layout › or :layout card_<name>, and
// then sits over its tile at cardTileEdge, 35% across, until floated again. Its layout, tile edge
// and tile size are kept as its geometry is, under its panel's id (tui.card_<name>.layout,
// .tileEdge, .tileSize: readCardTiles), never as Preferences rows.
//
// The panels are written into main.qml (cardPanelsQML), one for each card plugin found as the
// program is built. Then the set follows the folder
// (docs/decisions/plugins.md#card-panels-made-at-runtime): a card plugin added while AutoDoc runs
// gets its panel at once, and a removed one's goes. The host stages the registry's change, reloads
// the document with the new set (declaring the added cards' sources), and commits only when the
// reload succeeded; a refused change puts the set back (cardPanelsChanged).
//
// Closing the panel hides the card and never stops its plugin: Esc while the panel has the keys,
// its right-click menu's Close, its _ icon, or the plugin's host.close; only its x icon stops it. The plugin is told plugin.hide and runs
// on, its tables and its session with it; a command, its Plugins menu entry or its toggle opens the
// panel again (plugin.show); its toggle while the panel is open closes the panel the same way. It
// stops when the user turns it off (its Plugins menu's Turn off, Manage plugins), when it exits, or
// when AutoDoc quits.

// cardPanelsMarker is the line of main.qml the card panels are written after.
// It is inside the TileManager, after its last static member, so the panels are its members.
const cardPanelsMarker = "        // ---- the card plugins' panels ----\n"

// cardPanelPrefix begins every card panel's id; the plugin's name follows, its - as _.
const cardPanelPrefix = "card_"

// cardPanelID is the panel of the card plugin name: its Drawer's id, and the name its preferences
// and the document's App.<id>… values are kept under.
func cardPanelID(name string) string { return cardPanelPrefix + strings.ReplaceAll(name, "-", "_") }

// cardViewID is the card's view in its panel, which takes the keyboard.
func cardViewID(name string) string { return cardPanelID(name) + "View" }

// cardEdge is the edge a placement puts a card's panel at: an edge, or the centre, is itself; a
// corner is its side's (top-right is the right edge).
func cardEdge(place string) string {
	switch place {
	case "top-left", "bottom-left":
		return "left"
	case "top-right", "bottom-right":
		return "right"
	}
	return place
}

// cardPanel is a card plugin's panel.
type cardPanel struct {
	name  string
	entry pluginEntry // the manifest as it was found: its geometry's defaults
	view  *pluginView // the panel's PluginCard, once the document has built it
}

// fixCards are the card panels: the card plugins found when the program is built, fixed the first
// time they are asked for; then the set reconcileCards leaves. Panels, the document's text and its
// PluginCard type read the same.
func (pl *plugins) fixCards() []*cardPanel {
	if pl.cardOrder != nil {
		return pl.cardOrder
	}
	pl.cardOrder = []*cardPanel{}
	pl.cards = map[string]*cardPanel{}
	for _, e := range pl.pluginList {
		if e.reason != "" || !e.m.Card() {
			continue
		}
		c := &cardPanel{name: e.m.Name, entry: e}
		pl.cards[c.name] = c
		pl.cardOrder = append(pl.cardOrder, c)
	}
	return pl.cardOrder
}

// reconcileCards makes the card set the folder's runnable card plugins: a card that stays keeps its
// cardPanel (and its view), a new one is appended, a gone one is dropped. It returns the names it
// added and dropped, and undo, which puts the set back as it was.
func (pl *plugins) reconcileCards() (added, gone []string, undo func()) {
	prevOrder, prevCards := pl.fixCards(), pl.cards
	runnable := map[string]pluginEntry{}
	for _, e := range pl.pluginList {
		if e.reason == "" && e.m.Card() {
			runnable[e.m.Name] = e
		}
	}
	order, cards := []*cardPanel{}, map[string]*cardPanel{}
	for _, c := range prevOrder {
		if _, ok := runnable[c.name]; !ok {
			gone = append(gone, c.name)
			continue
		}
		order = append(order, c)
		cards[c.name] = c
	}
	for _, e := range pl.pluginList {
		if _, ok := runnable[e.m.Name]; !ok || cards[e.m.Name] != nil {
			continue
		}
		c := &cardPanel{name: e.m.Name, entry: e}
		order = append(order, c)
		cards[c.name] = c
		added = append(added, c.name)
	}
	pl.cardOrder, pl.cards = order, cards
	return added, gone, func() { pl.cardOrder, pl.cards = prevOrder, prevCards }
}

// cardsFollowFolder gives a card plugin found since the program was built its panel, and takes a
// gone one's away. A gone card's plugin stops first, here: its stop hides the card (stopFor), so its
// open panel closes and its Closed hook runs while its Drawer is there, before the host's reload
// drops it. A card's panel is open only while its plugin runs, since a run that ends hides it.
func (pl *plugins) cardsFollowFolder() {
	if pl.cardOrder == nil {
		return // the program is not built yet: it reads the folder as it is
	}
	added, gone, undo := pl.reconcileCards()
	if len(added)+len(gone) == 0 {
		return
	}
	for _, name := range gone {
		if r := pl.running[name]; r != nil {
			r.stopFor(plugin.CloseRemove, "")
			delete(pl.running, name)
		}
	}
	pl.c.CardPanelsChanged(undo)
}

// cardWithoutPanel reports a runnable card plugin the card set does not hold: one whose panel the
// host could not add (the change was refused, and said). It opens after a restart.
func (pl *plugins) cardWithoutPanel(e pluginEntry) bool {
	return pl.cardOrder != nil && e.reason == "" && e.m.Card() && pl.cards[e.m.Name] == nil
}

// cardSpecs are the card panels' specs.
func (pl *plugins) cardSpecs() []feature.PanelSpec {
	var out []feature.PanelSpec
	for i, c := range pl.fixCards() {
		out = append(out, pl.cardSpec(c, 80+i))
	}
	return out
}

func (pl *plugins) cardSpec(c *cardPanel, priority int) feature.PanelSpec {
	var places []string
	for _, p := range c.entry.m.Dialog.Placements {
		if edge := cardEdge(p); !slices.Contains(places, edge) {
			places = append(places, edge)
		}
	}
	name := c.name
	return feature.PanelSpec{ID: cardPanelID(name), View: cardViewID(name), Priority: priority, Icon: "⧉",
		Alive:  func() bool { return pl.running[name] != nil }, // a hidden card's plugin runs on
		Edge:   func(p feature.PrefsView) string { return pl.cardEdgeIn(p, name) },
		Places: places, Size: [2]int{10, 90}, Length: [2]int{20, 100},
		Default: func(edge string) (int, int) { return pl.cardDefault(name, edge) },
		Opened:  func(feature.PanelHost) { pl.cardOpened(name) },
		Closed: func(h feature.PanelHost) {
			pl.cardClosed(name)
			h.Keep(h.RestoreKeyboardHome())
		}}
}

// cardEntry is the card plugin name as the folder has it now, else as it was found at the start.
func (pl *plugins) cardEntry(name string) pluginEntry {
	if i := slices.IndexFunc(pl.pluginList, func(e pluginEntry) bool { return e.reason == "" && e.m.Name == name }); i >= 0 && pl.pluginList[i].m.Card() {
		return pl.pluginList[i]
	}
	return pl.cards[name].entry
}

// cardEdgeIn is the edge the card's panel opens at under p: its placement's.
func (pl *plugins) cardEdgeIn(p feature.PrefsView, name string) string {
	e := pl.cardEntry(name)
	place := e.m.Dialog.Placements[0]
	if chosen := asPrefs(p).pluginPlace[name]; slices.Contains(e.m.Dialog.Placements, chosen) {
		place = chosen
	}
	return cardEdge(place)
}

// cardDefault is the card's panel at an edge before the user sizes it: the manifest's width and
// height, with the border, as shares of the page; a height in percent is that share.
func (pl *plugins) cardDefault(name, edge string) (size, length int) {
	m := pl.cardEntry(name).m
	pw, ph := pl.c.PageSize()
	if pw <= 0 || ph <= 0 {
		pw, ph = 160, 48 // before the first layout: a terminal of a usual size
	}
	share := func(cells, of int) int { return (cells*100 + of - 1) / of }
	across := share(m.Dialog.Width+2, pw)
	down := m.Dialog.Height.Pct
	if down == 0 {
		down = share(m.Dialog.Height.Rows+2, ph)
	}
	switch edge {
	case "top", "bottom":
		size, length = down, across
	case "center":
		size, length = down, across
	default:
		size, length = across, down
	}
	return min(max(size, 10), 90), min(max(length, 20), 100)
}

// cardState is what the document reads of every card's panel: its heading, edge, size and length,
// and its tiling (pluginHost's CardTiling). The floating rectangle is every panel's (floatState).
func (pl *plugins) cardState() map[string]any {
	st := map[string]any{}
	for _, c := range pl.fixCards() {
		id := cardPanelID(c.name)
		edge := pl.cardEdgeIn(pl.c.Prefs(), c.name)
		size, length := pl.c.Prefs().PanelGeometry(id, edge)
		tiled, tileEdge, tileSize := pl.c.CardTiling(c.name, edge)
		st["App."+id+"Title"] = c.entry.label()
		st["App."+id+"Edge"] = edge
		st["App."+id+"Size"] = size
		st["App."+id+"Length"] = length
		st["App."+id+"Tiled"] = tiled
		st["App."+id+"TileEdge"] = tileEdge
		st["App."+id+"TileSize"] = tileSize
	}
	return st
}

// syncCards sets the card panels' edges and sizes as the preferences and the page now are.
func (pl *plugins) syncCards() {
	for _, c := range pl.fixCards() {
		pl.syncCard(c.name)
	}
}

func (pl *plugins) syncCard(name string) {
	id := cardPanelID(name)
	edge := pl.cardEdgeIn(pl.c.Prefs(), name)
	size, length := pl.c.Prefs().PanelGeometry(id, edge)
	tiled, tileEdge, tileSize := pl.c.CardTiling(name, edge)
	pl.c.Set("App."+id+"Edge", edge)
	pl.c.Set("App."+id+"Size", size)
	pl.c.Set("App."+id+"Length", length)
	pl.c.Set("App."+id+"Tiled", tiled)
	pl.c.Set("App."+id+"TileEdge", tileEdge)
	pl.c.Set("App."+id+"TileSize", tileSize)
}

// showCard opens the card's panel, its plugin running: focused, when focus says so. A panel the dock
// hid is shown again as it was (a minimized Drawer's open restores it), and one shown stays as it is
// but for the focus.
func (pl *plugins) showCard(r *pluginRun, focus bool) {
	id := cardPanelID(r.e.m.Name)
	if !pl.c.PanelOpen(id) {
		pl.syncCard(r.e.m.Name)
	}
	if !pl.c.PanelShown(id) {
		pl.c.Keep(pl.c.View(id, "open"))
	}
	if focus {
		pl.c.Keep(pl.c.View(cardViewID(r.e.m.Name), "forceActiveFocus"))
	}
}

// hideCard closes the card's panel; its plugin runs on (cardClosed tells it).
func (pl *plugins) hideCard(r *pluginRun) {
	if id := cardPanelID(r.e.m.Name); pl.c.PanelOpen(id) {
		pl.c.Keep(pl.c.View(id, "close"))
	}
}

// cardOpened follows the panel opened, however it was: the plugin started when it is not running,
// or told it is shown again.
func (pl *plugins) cardOpened(name string) {
	r := pl.running[name]
	if r == nil {
		pl.openPlugin(name)
		return
	}
	if r.hidden && !r.closing {
		r.hidden = false
		r.send(plugin.MethodShow, plugin.EmptyParams())
		pl.refreshPlugins()
	}
}

// cardClosed follows the panel closed, however it was: the plugin is told the keys left it, when it
// had them, and that it is hidden; it runs on.
func (pl *plugins) cardClosed(name string) {
	r := pl.running[name]
	if r == nil || r.closing {
		return
	}
	if r.focused { // a hidden panel is sent no focus change of its own
		r.focused = false
		if r.view != nil {
			r.view.syncKeys()
		}
		r.send(plugin.MethodFocus, plugin.FocusParams(false))
	}
	if !r.hidden {
		r.hidden = true
		r.send(plugin.MethodHide, plugin.EmptyParams())
		pl.refreshPlugins()
		route := "Plugins › " + pl.pluginTitle(name) + " › Reopen card"
		if keys := pl.pluginLetters["plugin."+name+"."+pluginToggle]; len(keys) > 0 {
			route = keys[0] + " or " + route
		}
		pl.c.Notify(pl.c.Trf("autodoc.notice.pluginpanels.card_hidden", pl.pluginTitle(name), route))
	}
}

// cardPanelsQML is the card panels, as main.qml declares a tileable panel (a member of its
// TileManager, as the terminal's is), for the cards in order.
func cardPanelsQML(cards []*cardPanel) string {
	var b strings.Builder
	for _, c := range cards {
		id := cardPanelID(c.name)
		fmt.Fprintf(&b, `        Panel {
            id: %[1]s
            TileManager.edge: App.%[1]sTileEdge; TileManager.edges: "left right top bottom"
            TileManager.size: App.%[1]sTileSize
            TileManager.minimumWidth: 20; TileManager.minimumHeight: 4
            TileManager.tiled: App.%[1]sTiled
            heading: App.%[1]sTitle
            edge: App.%[1]sEdge
            size: App.%[1]sSize
            length: App.%[1]sLength
            floating: App.%[1]sFloating
            floatX: App.%[1]sX; floatY: App.%[1]sY; floatWidth: App.%[1]sW; floatHeight: App.%[1]sH
            onPlaced: App.panelPlaced(%[2]q, x, y, width, height)
            minimumSize: 10
%[5]s            onResized: App.panelResized(%[2]q, size, length)
            onOpened: App.panelOpened(%[2]q)
            onClosed: App.panelClosed(%[2]q)
            PluginCard { id: %[3]s; plugin: %[4]q }
        }
`, id, id, cardViewID(c.name), c.name, cardWindowQML(c))
	}
	return b.String()
}

// cardWindowOps are the Drawer's names of a card's icons ([window] controls): its hide is the
// Drawer's minimize, a request the host answers by hiding the panel (cardWindow).
var cardWindowOps = map[string]string{"hide": "minimize", "maximize": "maximize", "close": "close"}

// cardWindowQML is a protocol-12 card's window controls, as its panel declares them: the icons its
// manifest lists, maximizable when it lists maximize, and each icon's request to cardWindow; "" for
// a card that lists none (or one below protocol 12, whose manifest can't).
func cardWindowQML(c *cardPanel) string {
	m := c.entry.m
	if m.Protocol < 12 || len(m.Window.Controls) == 0 {
		return ""
	}
	var ops []string
	for _, ctl := range manifests.WindowControls {
		if m.Controls(ctl) {
			ops = append(ops, cardWindowOps[ctl])
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "            windowControls: %q\n", strings.Join(ops, " "))
	if m.Controls("maximize") {
		b.WriteString("            maximizable: true\n")
	}
	for _, s := range []struct{ signal, control string }{
		{"onMinimizeRequested", "hide"}, {"onMaximizeRequested", "maximize"}, {"onCloseRequested", "close"},
	} {
		if m.Controls(s.control) {
			fmt.Fprintf(&b, "            %s: App.cardWindow(%q, %q)\n", s.signal, c.name, s.control)
		}
	}
	return b.String()
}

// windowOf is the manifest a card's window was built from: its panel's, the one cardWindowQML wrote
// its icons from, kept until AutoDoc restarts. Everything about a card's window reads it (its
// icons, what they do, the keys it leaves to AutoDoc, Maximize's reach), never the run's manifest,
// which a manifest edited while AutoDoc runs makes a later one: so the icons drawn and what the
// window does stay one list. The zero manifest for a name with no card panel.
func (pl *plugins) windowOf(name string) *manifest {
	if c := pl.cards[name]; c != nil {
		return &c.entry.m
	}
	return &manifest{}
}

// maximizableCards are the panels Maximize reaches among the cards: those whose window lists
// maximize (windowOf, the panel's manifest, at protocol 12).
func (pl *plugins) maximizableCards() []string {
	var out []string
	for _, c := range pl.fixCards() {
		if c.entry.m.Protocol >= 12 && c.entry.m.Controls("maximize") {
			out = append(out, cardPanelID(c.name))
		}
	}
	return out
}

// cardWindow is a press on a card's icon (App.cardWindow): hide its panel, its plugin running on, as
// Esc does; maximize its panel over the page or restore it, as F11 does; or stop its plugin, as its
// Plugins menu's Turn off does. A card not running has no icons to press, and a control its
// window does not list (windowOf: the manifest its icons were drawn from) is no icon of it: refused,
// whoever asks.
func (pl *plugins) cardWindow(name, control string) {
	r := pl.running[name]
	if r == nil || r.closing || !pl.windowOf(name).Controls(control) {
		return
	}
	switch control {
	case "hide":
		pl.hideCard(r) // cardClosed tells it plugin.hide
	case "maximize":
		pl.c.Keep(pl.c.View(cardPanelID(name), "toggleMaximize"))
	case "close":
		r.stopFor(plugin.CloseOff, "")
	}
}

// withCardPanels is src with the card panels written after its marker; src as it is when it has
// none (a layout of a test's own).
func (pl *plugins) withCardPanels(src []byte) []byte {
	cards := pl.fixCards()
	i := bytes.Index(src, []byte(cardPanelsMarker))
	if i < 0 || len(cards) == 0 {
		return src
	}
	at := i + len(cardPanelsMarker)
	out := append(slices.Clip(src[:at]), cardPanelsQML(cards)...)
	return append(out, src[at:]...)
}

// cardType is PluginCard, a card panel's view: plugin names the card plugin whose frames it shows
// and whose keys it takes.
func (pl *plugins) cardType() tuidecl.Type {
	return tuidecl.Type{Name: "PluginCard", Ctor: []string{"plugin"}, Build: func(b tuidecl.Build) (tuicore.Component, []string, error) {
		if len(b.Children) != 0 {
			return nil, nil, fmt.Errorf("a PluginCard takes no children (at %s)", b.Pos)
		}
		var name string
		consumed, err := b.ReadProps(map[string]tuidecl.Field{"plugin": tuidecl.StringField(&name)})
		if err != nil {
			return nil, nil, err
		}
		pl.fixCards()
		c := pl.cards[name]
		if c == nil {
			return nil, nil, fmt.Errorf("PluginCard: %q is not a card plugin (at %s)", name, b.Pos)
		}
		v := &pluginView{pl: pl, card: name}
		c.view = v
		if r := pl.running[name]; r != nil && r.view != nil { // the document built again (a theme)
			v.attach(r)
		}
		return v, consumed, nil
	}}
}

// cardFS is a directory of QML whose main.qml has the card panels written in: -dev's, read again on
// every reload.
type cardFS struct {
	fs.FS
	pl *plugins
	// layout writes in what the program running as a window adds: the GUI's relation views and its
	// own title bar (Host.windowLayout)
	layout func([]byte) []byte
}

func (c cardFS) Open(name string) (fs.File, error) {
	f, err := c.FS.Open(name)
	if err != nil || name != "main.qml" {
		return f, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	src, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	data := c.pl.withCardPanels(c.layout(src))
	return &memFile{Reader: bytes.NewReader(data), info: memInfo{FileInfo: info, size: int64(len(data))}}, nil
}

type memFile struct {
	*bytes.Reader
	info memInfo
}

func (m *memFile) Stat() (fs.FileInfo, error) { return m.info, nil }
func (m *memFile) Close() error               { return nil }

type memInfo struct {
	fs.FileInfo
	size int64
}

func (m memInfo) Size() int64 { return m.size }

// cardPanelsChanged makes the registry and the document follow the card set reconcileCards left:
// the registry's change is staged, the document reloaded with the set (the added cards' sources
// declared as it plans), and only then the change committed. A refused stage or reload is said, the
// card set is put back (undo), and the registry and the document are as they were
// (docs/decisions/plugins.md#card-panels-made-at-runtime). A reload that failed part-way latches
// the tree, and a remount would build every widget anew under a host bound to the old ones
// (attach), so AutoDoc says it must restart instead; once latched, no card reload is tried again.
// After the handler, as the theme switch's reload: a signal may still be emitting, and the engine
// reconciles only between emissions.
func (h *Host) cardPanelsChanged(undo func()) {
	h.p.Post(func() {
		mustRestart := func() {
			undo()
			h.notify(h.tr("autodoc.notice.pluginpanels.restart_needed"))
			h.plugins.refreshPlugins()
		}
		if h.p.Tree().Failed() { // an earlier reload latched it: only a restart rebuilds the screen
			mustRestart()
			return
		}
		refused := func(err error) {
			undo()
			h.failed("plugins", err)
			h.plugins.refreshPlugins()
		}
		specs, commit, err := stagePanels(h.reg.Panels, core{h}, h.plugins, h.plugins.Panels())
		if err != nil {
			refused(err)
			return
		}
		cards := slices.DeleteFunc(slices.Clone(specs), func(s feature.PanelSpec) bool { return !strings.HasPrefix(s.ID, cardPanelPrefix) })
		values := h.plugins.cardState()
		maps.Copy(values, floatState(h.prefs.panelFloat, cards))
		fresh := map[string]any{}
		for name, v := range values {
			if _, declared := h.p.Tree().Lookup(name); declared {
				h.set(name, v) // a card added again: declared the first time; set before the reload binds it
				continue
			}
			fresh[name] = v
		}
		base, err := h.layoutBaseNow()
		if err != nil {
			refused(err)
			return
		}
		if h.dev != "" && h.theme != "" { // -dev's file wears its own import; the screen wears h.theme
			base = themeImport.ReplaceAll(base, []byte("import autodoc.theme."+h.theme+" "+moduleVersion))
		}
		src := h.plugins.withCardPanels(base)
		if _, err := h.reloadCards(src, fresh); err != nil {
			if h.p.Tree().Failed() { // it failed part-way and latched the tree
				h.keep(err)
				mustRestart()
				return
			}
			refused(err)
			return
		}
		commit() // only now: the panel set, the dock and Arrange never name a card with no Drawer
		h.layoutSrc = src
		h.reloaded(src)
		h.plugins.refreshPlugins()
		h.loadPrefs() // an added card's kept tui.card_<name>.* geometry; applyPrefs sets the panel defs
	})
}
