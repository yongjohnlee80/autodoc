package tui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/golib/errs"
	tuicore "github.com/yongjohnlee80/golib/tui"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
	widgetcore "github.com/yongjohnlee80/golib/tui/widget/core"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
	"github.com/yongjohnlee80/golib/tui/widget/table"
)

// THE PLUGINS, A FEATURE — the Plugins menu, its dialogs and services, their commands on SPC p and
// in the catalog, the document feed, and adding and managing plugins (plugins.go and the plugin*.go
// files). The feature reaches the host through pluginHost: Core, and the few services only a plugin
// needs, each scoped to what is the plugins' own (their plugin.* catalog entries, their tui.plugin.*
// preferences).

// plugins is the plugins: the folder's, as found; those running; and their menu, letters and
// commands.
type plugins struct {
	c     pluginHost
	seams *seams // its host's (seams.go)
	// keyboard is a test's stand-in for the window's (pluginkeys.go); nil is the backend's
	keyboard  rawKeyboard
	away      bool // the whole window, or terminal, is without the keyboard (pluginView.Init)
	pluginOpt Plugins
	// the folder's plugins, as found, and the Plugins menu's rows
	pluginList []pluginEntry
	pluginRows *tuidecl.ListModel
	feedGen    int // numbers the document feed's pending send (pluginfeed.go)
	// SPC p: the chooser's plugins, its cursor, the plugin * asks a letter for and what it last said
	// (pluginpick.go); then each plugin's card, and the one shown in the list's place ("" for the
	// list; plugincmds.go)
	chooser     []pluginRow
	chooserAt   int
	chooserBind string
	chooserNote string
	pluginCards map[string]*pluginCard
	cardPlugin  string
	running     map[string]*pluginRun
	// stopping are the runs stopped and not yet shut down: out of running, their process still in its
	// close (shutDown). Loop-owned. A quit, a removal and an update wait for them: on Windows a
	// running program's folder can be neither removed nor renamed.
	stopping map[*pluginRun]struct{}
	// folders are the plugin folders a removal or an update owns, from the stop of their runs until
	// the folder is gone or swapped, and the reads of them that run off the loop: no run starts from
	// an owned folder (startPlugin), since it would run from a folder about to be deleted or moved,
	// and no read starts in one; a removal or an update waits for the reads already in it (own).
	// Safe from any goroutine.
	folders folderFence
	// folderReadWait and readGit are the folders' bound and their reads' git, its host's seams
	// (seams.folderReadWait, seams.pluginGit) handed over as the host wires it; readGit nil is git
	folderReadWait time.Duration
	readGit        func(ctx context.Context, env procenv.Env, dir string, args ...string) (string, error)
	// sessions are the plugins' session slots, by plugin name (protocol 7,
	// docs/decisions/plugins.md#plugin-sessions): memory only, until AutoDoc quits or the plugin is
	// removed. Loop-owned; acceptSession is their one writer, and a run gets a copy at its open,
	// never the map.
	sessions map[string]map[string]string
	// scriptsChanged reloads the Lua scripts (Host.reloadScripts): after the plugins are read again
	// (an install, an update, a removal), so a plugin's Lua package comes and goes with it
	scriptsChanged func()
	// the catalog's plugin entries by id, and their letters as F1 names them (plugincmds.go)
	pluginCmds    map[string]pluginCommandRef
	pluginLetters map[string][]string
	// adding and managing them (plugininstall.go): the change PluginConfirm asks about, and the
	// installed ones
	pendingPlugin  *candidate // the candidate on PluginConfirm, and it alone (candidate.go)
	cands          *candidates
	managedPlugins *feature.Rows[managedPlugin]
	managedSeq     uint64 // the manager's listings: only the latest one's answer is shown
	// the results panel's table, a plugin's (plugintable.go), and its export while one runs, in
	// the format last chosen (plugintable_export.go)
	results      *resultsTable
	export       *resultsExport
	exportFormat copyFormat
	// the bar (plugintable.go): its clause and each clause's text; ORDER BY's applied text and why
	// it did not parse, WHERE's why, the fields it offers for the word typed, and the view's note
	resultsClause                                                                           int
	clauseText                                                                              [2]string
	resultsOrder, resultsOrderErr, resultsFilter, resultsWhereErr, resultsHint, resultsNote string
	whereOn                                                                                 bool // a WHERE filters the view
	// the card plugins' panels, by name and in order: fixed when the program is built, then following
	// the folder (pluginpanels.go); nil until then
	cards     map[string]*cardPanel
	cardOrder []*cardPanel
}

func newPlugins(c pluginHost, s *seams, opt Plugins) *plugins {
	pl := &plugins{c: c, seams: s, pluginOpt: opt,
		pluginRows: tuidecl.NewListModel("key", "kind", "label", "enabled", "target", "rows"),
		running:    map[string]*pluginRun{}}
	pl.managedPlugins = feature.NewRows(tuidecl.NewListModel("key", "name", "place", "commit", "source"), pl.managedPluginRowOf)
	pl.results = &resultsTable{resident: s.resultsResident}
	pl.results.model = newResultsModel(pl.results, pl.fetchRows)
	pl.results.shown = pl.results.model
	pl.exportFormat = formatCSV
	pl.loadPlugins()
	return pl
}

func (*plugins) Name() string { return "plugins" }

func (pl *plugins) State() map[string]any {
	size, length := pl.c.Prefs().PanelGeometry(resultsPanel, "bottom")
	st := map[string]any{
		"App.plugins":            pl.pluginRows,
		"App.pluginChooserTitle": "SPC p — plugins",
		"App.pluginChooserText":  "",
		"App.pluginChooserHelp":  chooserHelp,
		"App.pluginUrl":          "",
		"App.pluginRisk":         pl.c.Tr("autodoc.text.plugininstall.a_plugin_is_a_program_that_runs_as_you_with_your"),
		"App.pluginConfirmTitle": "",
		"App.pluginQuestion":     "",
		"App.managedPlugins":     pl.managedPlugins.Model(),
		"App.pluginsHelp":        pl.c.Trf("autodoc.text.plugininstall.add_from_a_git_url_update_or_remove_the_one_unde", ""),
		"App.resultsRows":        pl.results.model,
		"App.resultsTitle":       "results",
		"App.resultsClauses":     resultsClausesModel(),
		"App.resultsClauseIndex": 0,
		"App.resultsClauseText":  "",
		"App.resultsOrder":       "",
		"App.resultsViewNote":    "",
		"App.resultsFilter":      "",
		"App.exportCanSave":      true,
		"App.resultsSortLine":    "",
		"App.exportHeading":      "",
		"App.exportMore":         "",
		"App.exportMoreShown":    false,
		"App.exportFormats":      exportFormatsModel(),
		"App.exportFormatIndex":  0,
		"App.exportFile":         "",
		"App.resultsShown":       false,
		"App.resultsSize":        size,
		"App.resultsLength":      length,
	}
	maps.Copy(st, pl.cardState())
	return st
}

func (pl *plugins) Commands() map[string]feature.Command {
	return map[string]feature.Command{
		"App.openPlugin":          feature.OneString("a plugin", pl.openPlugin),
		"App.cardWindow":          feature.TwoStrings("a card and its control", pl.cardWindow),
		"App.pluginEntry":         feature.OneString("a plugin's menu row or letter", pl.pluginEntry),
		"App.openPluginChooser":   feature.None(pl.openPluginChooser),
		"App.pluginChooserKey":    feature.OneString("a key on the SPC p chooser", pl.pluginChooserKey),
		"App.startAddPlugin":      feature.None(pl.startAddPlugin),
		"App.addPlugin":           feature.OneString("a git URL", pl.addPlugin),
		"App.pluginConfirmed":     feature.None(pl.pluginConfirmed),
		"App.pluginDeclined":      feature.None(pl.pluginDeclined),
		"App.pluginAudit":         feature.None(pl.pluginAudit),
		"App.managePlugins":       feature.None(pl.managePlugins),
		"App.startUpdatePlugin":   feature.OneNumber("a row", pl.startUpdatePlugin),
		"App.startRemovePlugin":   feature.OneNumber("a row", pl.startRemovePlugin),
		"App.placePlugin":         feature.OneNumber("a row", pl.placePlugin),
		"App.toggleResults":       feature.None(func() { pl.c.TogglePanel(resultsPanel) }),
		"App.copyResults":         feature.None(func() { pl.copyResults(formatTSV) }),
		"App.startExportResults":  feature.None(func() { pl.startExportResults("") }),
		"App.exportFormatChosen":  feature.OneNumber("a format's row", pl.exportFormatChosen),
		"App.chooseExportFile":    feature.None(pl.chooseExportFile),
		"App.exportResults":       feature.OneString("a file's path", pl.exportResults),
		"App.insertResults":       feature.None(pl.insertResults),
		"App.resultsClauseChosen": feature.NumberAndString("a clause and the text typed", pl.resultsClauseChosen),
		"App.applyResultsClause":  feature.OneString("a clause's text", pl.applyResultsClause),
		"App.resultsClauseTyped":  feature.OneString("a clause's text", pl.resultsClauseTyped),
		"App.resultsOrderChanged": feature.OneString("an ORDER BY", pl.resultsOrderChanged),
	}
}

// Catalog is the plugins' user commands (feature/catalog.go); their plugin.* entries, one per [[commands]]
// row, follow the folder through pluginHost (syncPluginEntries).
func (pl *plugins) Catalog() []feature.Entry {
	return []feature.Entry{
		feature.Builtin("plugins.add", "add a plugin by its registry name or a git URL", "App.startAddPlugin()", pl.startAddPlugin),
		feature.Builtin("plugins.manage", "manage plugins", "App.managePlugins()", pl.managePlugins),
		{ID: "plugins.update", Title: "update a plugin", Args: "<name>",
			Help: "update a plugin by its name, as Manage plugins › Update does: its new commit is asked about first. A plugin may name only itself",
			Run: func(x feature.Invocation) error {
				if len(x.Args) != 1 {
					return errors.New("plugins.update: takes a plugin's name")
				}
				return pl.updatePlugin(x.Args[0])
			}},
		feature.Builtin("plugins.commands", "plugin commands: choose a plugin, then one of its commands", "App.openPluginChooser()", pl.openPluginChooser),
		// the results panel (plugintable.go), and its rows, each command saying which rows it takes
		feature.Builtin("results.toggle", "results panel", "App.toggleResults()", func() { pl.c.TogglePanel(resultsPanel) }),
		feature.Builtin("results.copy", "results: copy selection (the selected cells, or the cursor's, as TSV)", "App.copyResults()", func() { pl.copyResults(formatTSV) }),
		feature.Builtin("results.copy_csv", "results: copy selection as CSV (its fields as a header)", "", func() { pl.copyResults(formatCSV) }),
		feature.Builtin("results.copy_json", "results: copy selection as JSON (an object per row)", "", func() { pl.copyResults(formatJSON) }),
		feature.Builtin("results.copy_markdown", "results: copy selection as a Markdown table", "", func() { pl.copyResults(formatMarkdown) }),
		feature.Builtin("results.select_all", "results: select every loaded row", "", pl.selectAllResults),
		{ID: "results.sort_asc", Title: "results: sort the loaded rows by a field, ascending", Args: "[field]",
			Help: "results: sort the loaded rows by a field (its 1-based position; the cursor's when none), ascending",
			Run:  func(inv feature.Invocation) error { return pl.sortResults("asc", inv.Args) }},
		{ID: "results.sort_desc", Title: "results: sort the loaded rows by a field, descending", Args: "[field]",
			Help: "results: sort the loaded rows by a field (its 1-based position; the cursor's when none), descending",
			Run:  func(inv feature.Invocation) error { return pl.sortResults("desc", inv.Args) }},
		{ID: "results.unsort", Title: "results: unsort, the rows in the query's order", Help: "results: unsort, the rows in the query's order",
			Run: func(inv feature.Invocation) error { return pl.sortResults("off", inv.Args) }},
		feature.Builtin("results.export", "results: export loaded rows…", "App.startExportResults()", func() { pl.startExportResults("") }),
		feature.Builtin("results.csv", "results: export loaded rows as CSV…", "", func() { pl.startExportResults(formatCSV) }),
		feature.Builtin("results.markdown", "results: insert loaded rows as a Markdown table", "App.insertResults()", pl.insertResults),
	}
}

// Panels is the results panel: a plugin's table (plugintable.go), at the bottom unless moved. Its
// closing lets the table go, and the keyboard goes back to the page. Then a panel for each card
// plugin (pluginpanels.go).
func (pl *plugins) Panels() []feature.PanelSpec {
	s := resultsPanelSpec()
	s.Opened = func(c feature.PanelHost) {
		c.Set("App.resultsShown", true)
		pl.bindResultsMenu()
	}
	s.Closed = func(c feature.PanelHost) {
		c.Set("App.resultsShown", false)
		pl.resultsClosed()
		c.Keep(c.RestoreKeyboardHome())
	}
	return append([]feature.PanelSpec{s}, pl.cardSpecs()...)
}

// resultsPanelSpec is the results panel: at the bottom, 35% of the window tall and its full width
// until the user sizes it, its size kept as every panel's is (panelsize.go).
func resultsPanelSpec() feature.PanelSpec {
	return feature.PanelSpec{ID: resultsPanel, View: resultsView, Priority: 70, Icon: "⌗",
		Edge: func(feature.PrefsView) string { return "bottom" }, Places: []string{"bottom"},
		Size: [2]int{10, 90}, Length: [2]int{20, 100}, Default: func(string) (int, int) { return 35, 100 }}
}

// Keys is SPC p, the plugins' chooser, then a plugin's card in its place. It is the plugins' own
// (views/PluginChooser.qml), its letters the user's and the plugins' (pluginpick.go, plugincmds.go),
// so it is not a key card of the catalog's: Cards is none.
func (*plugins) Keys() []feature.Key {
	return []feature.Key{{Card: feature.Leader, Seq: "p", Show: "p", Does: "plugin commands", Run: "App.openPluginChooser()", Group: feature.GroupWindow}}
}
func (*plugins) Cards() []feature.Card { return nil }

// repaintCards paints each running card again: its picture or its cells, as Plugin pixels and image
// previews now say. A picture is consulted at a paint (tuicore.ImageReporter), so a choice no paint
// follows would leave the card as it was.
func (pl *plugins) repaintCards() {
	for _, r := range pl.running {
		if r.view != nil {
			r.view.MarkDirty()
		}
	}
}

// PreferencesChanged lays the SPC p letters out again, the plugins' and their commands': the user's
// choices are preferences; and the
// results panel takes the size the user left it at.
func (pl *plugins) PreferencesChanged() {
	pl.repaintCards()
	pl.refreshPlugins()
	size, length := pl.c.Prefs().PanelGeometry(resultsPanel, "bottom")
	pl.c.Set("App.resultsSize", size)
	pl.c.Set("App.resultsLength", length)
	pl.syncCards()
}

// ThemeChanged tells the running plugins the theme the screen now wears.
func (pl *plugins) ThemeChanged() { pl.themePlugins() }

// LanguageChanged composes again the plugins' text on screen: the Plugins menu and the SPC p
// chooser, the results panel's heading, and an open PluginConfirm. A dialog composed as it opens
// (the registry, the export, the manager) speaks the new language when it opens next.
func (pl *plugins) LanguageChanged() {
	pl.refreshPlugins()
	pl.showChooser()
	pl.showResultsTitle()
	pl.c.Set("App.pluginRisk", pl.c.Tr("autodoc.text.plugininstall.a_plugin_is_a_program_that_runs_as_you_with_your"))
	pl.c.Set("App.pluginsHelp", pl.c.Trf("autodoc.text.plugininstall.add_from_a_git_url_update_or_remove_the_one_unde", pl.pluginOpt.Dir))
	if pl.pendingPlugin != nil {
		pl.showPluginQuestion(pl.pendingPlugin)
	}
}

// Stopped stops every running plugin, all at once, each within the seams' pluginGrace of being asked to close
// and pluginTermGrace of SIGTERM before SIGKILL (pluginRun.shutdown, whose waits carry their NOTE:):
// quitting waits at most those two for a plugin that hangs, never on it.
// An export not finished is cancelled first, its .part removed.
func (pl *plugins) Stopped() {
	pl.stopExport()
	pl.stopPlugins()
}

// The page's lifecycle is the document feed's: a page shown, a pause in typing and a cursor move
// each send the document once things rest (feedSoon). Its Version is the page's own (Page.Version),
// so a shown page and an edit raise it and a move does not.
func (pl *plugins) Shown(feature.Page)  { pl.feedSoon() }
func (pl *plugins) Edited(feature.Page) { pl.feedSoonAfter(max(pl.seams.pluginFeed-editPause, 0)) }
func (pl *plugins) Moved(int, int) {
	pl.feedSoon()
}
func (*plugins) Reread(feature.Page) {}
func (*plugins) Closed()             {}

// pluginHost is what the plugins reach of the host: Core, and the services only a plugin needs. The
// catalog and preference services are scoped: a plugin.* entry, a tui.plugin.* preference; anything
// else is refused with ErrNotPluginEntry or ErrNotPluginPref.
type pluginHost interface {
	feature.Core
	// Attached reports whether the program runs: a plugin's dialog and the card's text need it
	Attached() bool
	// FocusPage gives the page's editor the keyboard
	FocusPage() error
	// DaemonAddress is where the session dials now
	DaemonAddress() string
	// Overlay is where a dialog plugin's float attaches
	Overlay() (*widgetcore.OverlayHost, bool)
	// HasCatalog reports whether the catalog is built (the registry is assembled)
	HasCatalog() bool
	PluginEntries() []*feature.Entry         // the catalog's plugin.* entries
	AddPluginEntry(e feature.Entry) error    // a plugin.* entry; ErrNotPluginEntry for any other
	RemovePluginEntries()                    // every plugin.* entry
	CommandsChanged()                        // F1 and the command line list the commands again
	RunEntry(id string, args []string) error // a plugin's host.call of a catalog command
	MenuRows() *feature.MenuRows             // the menus' added rows: a manifest's [[menu]] joins them (feature/menurows.go)
	// SetPluginPref sets a tui.plugin.* preference, applied and stored; ErrNotPluginPref for any other
	SetPluginPref(name, value string) error
	// CardTiling is the card's tiling as the preferences have it now, its panel docked at edge: its
	// Layout tiled or not, its tile's edge and size (cardtiles.go)
	CardTiling(name, edge string) (tiled bool, tileEdge string, size int)
	// CardHostKeys are the keys a protocol-12 card leaves to the Window: F6 and Shift+F6, and
	// maximize's when the card lists it (cardwindow.go)
	CardHostKeys(maximize bool) tuidecl.Keys
	// LaunchConsent runs start for the plugin name (title its label) whose manifest says start =
	// "launch" once the user allows it: at once when allowed before, never when refused before,
	// else after asking (pluginlaunch.go)
	LaunchConsent(name, title string, start func())
	Context() context.Context // the program's lifetime: a running plugin's calls end with it
	// After runs fn on the loop once d has passed (the feed's rest after typing and moving)
	After(d time.Duration, fn func())
	Theme() string                                        // the theme the screen wears
	Cursor() (line, col int)                              // the editor's cursor, in its columns
	Selection() (line, col, endLine, endCol int, ok bool) // the editor's selection, if any
	// NotifyAs is a plugin's or Lua's notice, its id under ns (notify.go)
	NotifyAs(ns, id, msg string, ongoing bool)
	Keep(err error)
	// PanelOpen reports whether panel id is open (the results panel opens for a plugin's table)
	PanelOpen(id string) bool
	// DockPanel forgets a panel's floating rectangle: a card's, moved to another edge
	DockPanel(id string)
	// SurfaceBackend is the backend the App runs on: under --gui the window's, whose streams a
	// plugin's pixel surface draws through (pluginsurface_gui.go); nil in a test of its own
	SurfaceBackend() tuicore.Backend
	// TerminalPictures reports whether a plugin's pixel surface shows in this terminal: kitty's
	// graphics confirmed, View › Image previews on and Preferences › Plugin pixels in a terminal on
	// (pluginsurface_cells.go); false in a window
	TerminalPictures() bool
	// PageSize is the page's size in cells, as last laid out; 0 before its first layout. A card's
	// panel is sized from it until the user sizes it
	PageSize() (w, h int)
	// TableCore is the table behind a cell-cursor TableView, by its id; nil when there is none
	TableCore(id string) *table.TableCore
	// ResultsTable is the cell-cursor TableView's DataTable, by its id: its menu; nil when none
	ResultsTable(id string) *table.DataTable
	// CopyText puts text on the clipboard, reporting whether there is one
	CopyText(text string) bool
	// SetEditorRegister makes a table yank available to the editor's p/P commands.
	SetEditorRegister(text string)
	// BindResultsCompleter installs the loaded table's field-name completion in the results bar.
	BindResultsCompleter(widgetcore.TextCompleter)
	// InsertBlock puts text into the page at the cursor, on lines of its own: one undo step
	InsertBlock(text string) error
	// BrowseFolder is where a file dialog starts: the open file's folder, the workspace's, or home
	BrowseFolder() string
	// RootOf is workspace ws's folder, absolute; "" until it is listed (a document's Root)
	RootOf(ws string) string
	// CardPanelsChanged makes the registry and the document follow the card set reconcileCards
	// left: staged, reloaded, then committed; undo puts the card set back when the change is refused
	CardPanelsChanged(undo func())
}

// The scoped services' refusals.
var (
	ErrNotPluginEntry = errs.Sentinel(errs.ErrInvalidArgument, "not a plugin.* catalog entry")
	ErrNotPluginPref  = errs.Sentinel(errs.ErrInvalidArgument, "not a tui.plugin.* preference")
)

// The host's pluginHost: core's, with these.

func (c core) Attached() bool                           { return c.h.p != nil }
func (c core) Overlay() (*widgetcore.OverlayHost, bool) { return c.h.p.Overlay() }
func (c core) SurfaceBackend() tuicore.Backend          { return c.h.backend }
func (c core) TerminalPictures() bool                   { return c.h.terminalPictures() }
func (c core) HasCatalog() bool                         { return c.h.cat != nil }
func (c core) CardPanelsChanged(undo func())            { c.h.cardPanelsChanged(undo) }
func (c core) CommandsChanged()                         { c.h.commandsChanged() }
func (c core) RunEntry(id string, args []string) error  { return c.h.cat.Run(id, args) }
func (c core) Context() context.Context                 { return c.h.ctx }
func (c core) After(d time.Duration, fn func())         { c.h.after(d, fn) }
func (c core) Theme() string                            { return c.h.theme }

// ReadAbsolute and WriteAbsolute are a file anywhere on the daemon's disk, by its absolute path:
// the host's readFile and writeFile (file.read, file.write) for a feature, as {content, version}.
func (c core) ReadAbsolute(ctx context.Context, path string) ([]byte, string, error) {
	res, err := c.h.readOutside(ctx, path)
	if err != nil {
		return nil, "", err
	}
	m := feature.AsMap(res)
	b, _ := m["content"].([]byte)
	return b, feature.Str(m, "version"), nil
}
func (c core) WriteAbsolute(ctx context.Context, path string, content []byte, version string) (string, error) {
	res, err := c.h.writeOutside(ctx, path, content, version)
	if err != nil {
		return "", err
	}
	return feature.Str(feature.AsMap(res), "version"), nil
}

// ThemeNames and ThemeLabels are the themes the window can wear: golib's and the user's.
func (c core) ThemeNames() []string         { return c.h.themeNames() }
func (c core) ThemeLabels() []string        { return c.h.themeLabels() }
func (c core) NotifyOngoing(id, msg string) { c.h.notifyOngoing(id, msg) }
func (c core) NotifyDone(id, msg string)    { c.h.notifyDone(id, msg) }
func (c core) NotifyOngoingClick(id, msg string, onClick func()) {
	c.h.post(widgetcore.Toast{ID: id, Text: msg, Ongoing: true, OnClick: onClick})
}
func (c core) NotifyAs(ns, id, msg string, ongoing bool) {
	c.h.notifyAs(ns, noticeReq{id: id, text: msg, ongoing: ongoing})
}
func (c core) BrowseFolder() string { return c.h.browseFolder() }

func (c core) PanelShown(id string) bool { return c.h.panelOpen[id] && !c.h.panelHidden(id) }
func (c core) RootOf(ws string) string   { return c.h.rootOf(ws) }

func (c core) PageSize() (w, h int) {
	ed, ok := c.h.editor.(interface{ Context() *tuicore.Context })
	if !ok || ed.Context() == nil {
		return 0, 0
	}
	ctx := ed.Context()
	r, ok := ctx.ResolveAnchor(ctx.NodeAnchor())
	if !ok {
		return 0, 0
	}
	return r.W, r.H
}

func (c core) TableCore(id string) *table.TableCore {
	if t := c.ResultsTable(id); t != nil {
		return t.Core()
	}
	return nil
}

func (c core) ResultsTable(id string) *table.DataTable {
	if c.h.p == nil {
		return nil
	}
	comp, ok := c.h.p.Find(id)
	if !ok {
		return nil
	}
	return tuidecl.TableOf(comp)
}

func (c core) CopyText(text string) bool { return c.h.p != nil && c.h.p.App().CopyToClipboard(text) }

func (c core) SetEditorRegister(text string) {
	if c.h.core != nil {
		c.h.core.SetRegister(text, false)
	}
}

func (c core) BindResultsCompleter(complete widgetcore.TextCompleter) {
	if c.h.p == nil {
		return
	}
	if input, ok := tuidecl.FindAs[*widgetcore.TextInput](c.h.p, "resultsText"); ok {
		input.SetCompleter(complete)
	}
}

// InsertBlock puts text into the page as a block of its own: on the cursor's line when that is
// empty, else after it, with a blank line before and after wherever its neighbour has text, so a
// Markdown block (a table) neither joins the paragraph above nor swallows the line below. One undo
// step; a read-only page refuses it.
func (c core) InsertBlock(text string) error {
	ed := c.h.core
	if ed == nil {
		return errors.New("no page is open")
	}
	if ed.ReadOnly() {
		return editor.ErrReadOnly
	}
	blank := func(ln int) bool { return strings.TrimSpace(ed.LineAt(ln)) == "" }
	line, _ := ed.Line()
	text = strings.TrimSuffix(text, "\n")
	at := editor.TextPos{Line: line}
	if blank(line) {
		if line > 0 && !blank(line-1) {
			text = "\n" + text
		}
	} else {
		at.Col = len(ed.LineAt(line)) // past its last cluster: clamped to the line's end
		text = "\n\n" + text
	}
	if line+1 < ed.LineCount() && !blank(line+1) {
		text += "\n"
	}
	return ed.Batch(func() error {
		_, err := ed.Insert(at, text)
		return err
	})
}

func (c core) ThemeValues(name string) (map[string]string, error) { return c.h.themeValues(name) }

func (c core) PluginEntries() []*feature.Entry {
	if c.h.cat == nil {
		return nil
	}
	var out []*feature.Entry
	for _, e := range c.h.cat.Entries() {
		if e.Source == feature.SourcePlugin {
			out = append(out, e)
		}
	}
	return out
}

func (c core) AddPluginEntry(e feature.Entry) error {
	if e.Source != feature.SourcePlugin || !strings.HasPrefix(e.ID, "plugin.") {
		return fmt.Errorf("%s: %w", e.ID, ErrNotPluginEntry)
	}
	return c.h.cat.Add(e)
}

func (c core) RemovePluginEntries() {
	for _, e := range c.PluginEntries() {
		c.h.cat.Remove(e.ID)
	}
}

func (c core) SetPluginPref(name, value string) error {
	if !strings.HasPrefix(name, prefPluginPrefix) {
		return fmt.Errorf("%s: %w", name, ErrNotPluginPref)
	}
	c.h.setPref(name, value, func(p *prefs) {
		// the maps are shared with the prefs in effect: written anew, never in place
		p.pluginKeys, p.pluginPlace, p.pluginLetter = maps.Clone(p.pluginKeys), maps.Clone(p.pluginPlace), maps.Clone(p.pluginLetter)
		readPluginPref(p, name, value)
	})
	return nil
}

func (c core) Cursor() (line, col int) {
	if c.h.core == nil {
		return 0, 0
	}
	return c.h.core.Line()
}

func (c core) Selection() (line, col, endLine, endCol int, ok bool) {
	if c.h.core == nil {
		return 0, 0, 0, 0, false
	}
	return c.h.core.SelectionRange()
}
