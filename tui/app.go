// Package tui is AutoDoc's terminal UI (`autodoc --ui`): its screen written in QML, over the daemon's
// RPC API. It follows the auto family's TUI/QML structure (the KB convention
// tui-qml-program-structure): the document owns structure, the host owns behaviour.
//
// The host is spread over one file per concern:
//
//	app.go        the Host, and New, which assembles it
//	modules.go    the QML the program ships, and the modules that offer it
//	state.go      the App singleton's state: what the document reads
//	commands.go   the App singleton's commands: what the document invokes
//	feature/work.go       background work, and bringing its result back
//	client.go     the session: the only path to the daemon
//	session.go    connecting, and reconnecting when the connection ends
//	workspace.go  the workspaces, and switching between them
//	files.go      the file in the editor: opening, saving, conflicts, unsaved changes
//	feature/search.go     the workspace's files, as the pickers filter them
//	feature/pick.go       the one picker core, pick[T], behind Picker.qml and the App.pick* commands
//	searchpick.go the search picker: the daemon's search as it is typed, and its hits
//	filepick.go   File › Open and the draft's name: pickers over the workspace's files
//	marks.go      words marked over Markdown's highlighting: the search's and the find's
//	explorer.go   the explorer: every workspace's folders and files, as a tree
//	relations.go  the Relations drawer (SPC l)
//	outside.go    files outside every workspace: Open file…, New file…
//	panels.go     the panels' drawers, and moving between them and the page
//	progress.go   the daemon's work left, on the status line
//	prefs.go      the preferences, kept in the daemon's store
//	providers.go  Preferences › Embedding: the providers, their models and usage
//	rankers.go    AI models › Ranker Models: the rankers, the one in use, its window and usage
//	theme.go      View › Theme: switching the theme import at runtime
//	help.go       the help and the about text
//	plugins.go    the Plugins menu: the plugins folder, and a plugin's dialog
//	plugininstall.go  adding a plugin from a git URL, and managing the installed ones
package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yongjohnlee80/golib/decl"
	"github.com/yongjohnlee80/golib/highlight"
	tuicore "github.com/yongjohnlee80/golib/tui"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
	"github.com/yongjohnlee80/golib/tui/i18n"
	widgetcore "github.com/yongjohnlee80/golib/tui/widget/core"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
	"github.com/yongjohnlee80/golib/tui/widget/htmlview"
	"github.com/yongjohnlee80/golib/vfs"
	"github.com/yongjohnlee80/golib/vfs/local"

	"github.com/yongjohnlee80/autodoc/core/kind"
	"github.com/yongjohnlee80/autodoc/core/registrations"
	"github.com/yongjohnlee80/autodoc/internal/install"
	"github.com/yongjohnlee80/autodoc/internal/opener"
	"github.com/yongjohnlee80/autodoc/internal/profiling"
	"github.com/yongjohnlee80/autodoc/internal/usertheme"
	"github.com/yongjohnlee80/autodoc/script"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/crew"
	"github.com/yongjohnlee80/autodoc/tui/explorer"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/autodoc/tui/relations"
	"github.com/yongjohnlee80/autodoc/tui/searchsetup"
)

// Host is the program behind qml/main.qml.
type Host struct {
	p        *tuidecl.Program
	session  *Session
	seams    seams              // its own copy of Options.seams, or defaultSeams; its features hold a pointer to it
	reg      *feature.Registry  // the features, merged (feature/feature.go)
	cat      *feature.Catalog   // the user commands, every source's (feature/catalog.go): the registry's
	asker    *feature.Asker     // the one yes-or-no question (feature/ask.go)
	prefRows []feature.PrefSpec // every preference declared, the host's and the features' (feature/prefspec.go)
	keys     feature.Keyset     // the keys and their cards, the host's and the features' (feature/keys.go)
	noDaemon bool               // the features were told that no daemon answers (feature.Unconnected)
	started  bool               // the first preferences were applied: the program has started (applyPrefs)
	saidSeq  uint64             // each say's count: a late answer speaks only if nothing was said since its own words
	editor   editorWidget       // main.qml's Editor, terminal or native (editor.go)
	core     *editor.EditorCore // its core: the text, the cursor and the modes
	gui      bool               // in a window (Options.GUI): the theme kept is gui.theme
	ctx      context.Context
	cancel   context.CancelFunc

	// comparing is the conflict's Compare open now, or nil (compare.go)
	comparing *compareSource

	// todoNoted are the workspaces' todo_excluded already said this session, by name and patterns
	todoNoted map[string]bool

	about      string
	aboutInfo  AboutInfo // what Help › About lists (help.go)
	connectErr error     // the last connect's failure, which About's text names (help.go), as it did when composed
	// layoutSrc is the layout as last loaded, dev the -dev directory ("" for none), theme the one
	// the screen wears (theme.go). layoutBase is layoutSrc before the card panels are written in:
	// a theme switch and a card set's change both write the current set into it (pluginpanels.go).
	layoutSrc  []byte
	layoutBase []byte
	// reloadCards reloads the document for a card set's change; a test replaces it to refuse one
	reloadCards  func(src []byte, sources map[string]any) (decl.Result, error)
	dev          string
	theme        string
	language     string    // the UI's language, golib's tag (language.go); "" until the preferences apply
	productText  *i18n.Set // the product's own texts (productCatalog); nil until the first is asked for
	themeCatalog *usertheme.Catalog

	// the models the document binds
	workspaces, managed *feature.Rows[wsInfo] // the daemon's workspaces: the picker's and the manager's
	wsProviders         *tuidecl.ListModel
	kbTypes             *tuidecl.ListModel       // the add dialog's KB type field (kbtype.go)
	vectors             *feature.Rows[vectorRow] // the workspace's models (vectors.go)
	// vectorsSeq numbers the vectors listings (loadVectors): only the latest is shown, so an open's
	// listing answering after a purge's never shows the purged model again; vectorsLoading counts
	// those in flight, a stale one too until its answer is dropped
	vectorsSeq     uint64
	vectorsLoading int

	// the pickers (feature/pick.go): the search's, File › Open's and the draft's name (the outline's is
	// outline.go's); the search's own state, and its words
	searchPick        *feature.Pick[hit]
	openPick, newPick *feature.Pick[string]
	searchSeq         uint64
	searchCancel      context.CancelFunc
	searchQuery       string
	searchOpen        bool
	lastSearchError   string
	searchWaiting     bool
	searchWaitToast   bool
	marks             marks
	findMarks         marks // the page find's words, as the page's highlighter marks them (find.go)

	// find in a pane (find.go): the last find, and the cursors of the panes it moves
	find findState
	// the Relations drawer (relations.go), a feature of its own; the jump list across the
	// documents (navigation.go)
	rel   *relations.Related
	jumps *editor.JumpList

	// the preferences (prefs.go), and the panels open now (panels.go)
	prefs prefs
	// whose files (workspacerename.go): the UID of the workspace in use, the UID each name that was lost
	// was of, the names lost so far in order, and what waits for the listing on its way
	wsUID       string
	wsWas       map[string]string
	wsMoved     []string
	wsUnsettled bool
	wsUnlisted  bool // the listing that was to say it failed, and is asked for again
	wsWaits     []func()
	wsRefused   map[string]int // the refusals in a row of each workspace's requests, by its UID (heed)
	prefWrites  []prefWrite    // the first being written, unless prefsHeld (prefs.go)
	prefsHeld   bool           // the first is for one store, and none is adopted: adoptGrants writes it
	// prefsLoading counts the preference.lists in flight; prefsSetMeanwhile is what was stored since
	// the first began, and what was still being written as it began, laid over each answer
	// (loadPrefs); prefsReread reads the list once more after the last answers: the store refused a
	// value while they were read (prefRefused)
	prefsLoading                   int
	prefsSetMeanwhile              map[string]string
	prefsReread                    bool
	connected                      bool              // to the daemon: the status line shows while not (prefs.go)
	connecting                     bool              // a Connect is out: one at a time (session.go)
	published                      map[int]published // the buffers' watchers (bufferwatch.go)
	telling, tellAgain             bool
	reading                        *bufferRead // the read that has them told now, if one has
	tellsBuffers                   bool        // the program runs: the watchers are told from here on (attach)
	projectGen                     uint64      // one more each time another program's project moves (productproject.go)
	kbSaid                         saidKB
	rechecked                      uint64 // the connection whose open files were checked with no workspace entered
	mismatchOpen, mismatchRecovery bool
	installedNow                   installedBuild // another program's installed autodoc, as last asked (productrestart.go)
	// the registrations (registrations.go): this binary's, the daemon's, and the kinds a file is
	// read as, which are the daemon's; whether the restart was offered, a mismatch that cannot be
	// offered noted, and a restart for them, or any restart, accepted, this session
	ownTables, daemonTables                registrations.Tables
	kinds                                  kind.Registrations
	registrationOffered, registrationNoted bool
	registrationRestart, restartAccepted   bool
	panelOpen                              map[string]bool
	panelMax                               map[string]bool // a panel maximized (its Drawer's changed signal; panelChanged)
	maximizableOpened                      []string        // the terminal and the agents, the most recently opened first (maximizePanel)
	lastPanel                              string          // the panel opened last (Arrange panel)
	tutorialAt                             int             // the tutorial's page shown (tutorial.go)
	fonts                                  FontControl     // the window's fonts; nil in a terminal (fonts.go)
	families                               func(mono bool) []string
	defaultCellFont                        string
	chart                                  func(spec []byte, theme string) (string, error) // Options.Chart
	fontsApplied                           appliedFonts
	panelText                              panelText               // the agent and terminal panels' text size (paneltext_gui.go)
	fontGens                               map[uint64]appliedFonts // the fonts set at each generation, for the grid's (fontsFit)
	cellFonts, proseFonts                  []string                // the Fonts dialog's choices, "" the default first
	cellFontModel, proseFontModel          *tuidecl.ListModel
	termFontModel                          *tuidecl.ListModel // the terminals' face chooser: the cell font's first, then cellFonts
	lookWas                                lookWas            // the terminals' look when Theme and font… opened (terminallook.go)
	arrange                                *arrangeState      // an arrangement in progress (arrange.go)
	arranged                               string             // the panel an arrangement kept, given the keyboard as its card closes (arrange.go)
	// Stateful terminal and agent behavior is owned by these Features.
	terminals  *terminals
	agents     *agents.Agents
	crew       *crew.CrewHost   // the window's crew scope (crewhost.go)
	work       *workSession     // the session whose own process the agents live in; nil: they are the window's
	crewInbox  *crew.Inbox      // the human's crew inbox in this window (crewinbox.go)
	inboxView  *crew.InboxView  // the inbox dialog: the user's mail, SPC a i (crewinboxview.go)
	grantsView *crew.GrantsView // Agent permissions: the grants given, and Revoke (grants.go)
	// revisionOf is the buffer whose revision each agent was given last, by its codename (editorsocket.go)
	revisionOf map[string]int
	// The recent-files Feature owns its rows and persisted list.
	recent *explorer.Recent
	tiles  *tiles // the base's Layout: each window's tiling preferences (tilelayout.go)
	// the explorer (explorer.go), a feature of its own: find searches its rows (FindPane)
	explorer *explorer.Explorer

	// the AI models dialog (aimodels.go), a feature of its own: the host lists its providers again
	// when the workspace's vectors change under them (vectors.go), and its rankers when the daemon
	// says the ranker in use changed (events.go)
	ai *searchsetup.AIModels

	hitsRanked string // the hits' title's note of their order (rankedTitle)
	// the search's stages (stages.go): the ranker in use, who it is and how its box names it ("" for
	// none), and the stages the boxes last asked for
	stageRankerID, stageRanker string
	stagesSent                 string
	// stageRankerSeq numbers the ranker's reads (loadStageRanker): only the latest is shown, so one
	// read before a ranker change never names the old ranker after it; stageRankerLoading counts
	// those in flight; stageRankerRefresh is a search again owed by any of them, the latest's to do
	stageRankerSeq     uint64
	stageRankerLoading int
	stageRankerRefresh bool

	// the workspace in use, and the epoch: moved by a switch and a reconnect, so an answer asked
	// under another workspace or connection is dropped (workspace.go)
	ws string
	// the settings dialog (settings.go): what it was opened on, and the tab it is on
	settings    settingsBase
	settingsTab int
	// kbTypeSeq fences the KB type field's staging, and kbStaged is the type it staged (kbtype.go)
	kbTypeSeq uint64
	kbTypeKey string // the KB type field's chosen key, kept as its list reloads
	// cands are the live installs and updates, each a candidate (candidate.go)
	cands *candidates
	// registryNow is the registry's list as last loaded (registry.go); nil before any list opened
	registryNow *registryList
	// registrySeq numbers the registry's fetches for that list (registryLoad): the latest begun is kept
	registrySeq uint64
	kbStaged    *stagedKBType
	kbStage     func(context.Context, string) stagedKBType // a test's stager; nil is stageKBType's clone
	kbResume    *kbResume                                  // a partial add's type, kept for its Save to finish (kbtype.go)
	// dialogSeq numbers the manager dialogs' opens (withCurrent): only the latest shows
	dialogSeq uint64
	// wsListSeq numbers the workspace listings (loadWorkspaces): only the latest is shown, so one
	// read before a rename and answering after it never puts the old name back; wsListing counts
	// those in flight, a stale one too until its answer is dropped
	wsListSeq uint64
	wsListing int
	// the event log's cursor (events.go), and whether the next workspace entered keeps the draft
	// a peer's removal of this one left
	evCursor int64
	// the image previews (preview.go): previewGen numbers them, the latest wins; graphicsOverride
	// replaces the terminal's kitty graphics answer in tests, and rasterizeOverride the headless
	// browser
	previewGen        uint64
	diagramImage      bool          // the Mermaid preview is an image, not its fallback
	diagramHelpText   string        // what the Mermaid preview's help line says
	imagePreview      previewing    // the image preview open, to zoom it (preview.go)
	htmlPane          htmlPaneState // the native HTML preview beside the editor, under --gui (htmlpane.go)
	graphicsOverride  func() tuicore.Tri
	rasterizeOverride func(context.Context, []byte, htmlview.Page) ([]byte, error)
	// the outline and the breadcrumb (outline.go), a feature of its own; crumbs is the breadcrumb
	// it puts after the file's name (Core.Crumbs)
	outline   *explorer.Outliner
	crumbs    []string
	focusSent time.Time
	entered   bool // ws was entered on this connection's listing
	// a restart under way: the version it stops, and its daemon's process, which the reconnect
	// waits out (restart.go)
	restartFrom string
	restartPID  int64
	restarting  bool   // a product's restart is under way: the installed autodoc has not answered
	restartTo   string // the run a product's restart brought up, as the installed autodoc named it
	// the daemon each open question about a restart was asked about: Yes stops that run or none
	// (restartTarget). The mismatch dialog's, and the registrations dialog's.
	mismatchTarget, registrationTarget restartTarget
	// About's Update (update.go): the record's reader (tests stand in for install.Current), a
	// restart under way that relaunches once the new backend answers, and a quit that relaunches
	installRecord        func() (install.Record, bool, error)
	relaunchAfterRestart bool
	sessionList          *sessionList               // Go › Sessions (sessionlist.go)
	nextSession          string                     // the session to relaunch in, chosen in the list (sessionlist.go)
	layoutEvery          time.Duration              // layoutEvery; a test's is shorter
	layoutComing         map[*openBuffer]layoutFile // the files that the layout opened, by their buffers
	sessionNone          string                     // why this window has no session, though it was to have one; said at the start
	workspaceGone        string                     // the workspace the session was in, which the daemon has no more; said at the start
	layoutAsked          bool                       // the session's layout was asked for (sessionlayout.go)
	layoutKnown          bool                       // and the daemon has answered
	nextFolder           string                     // and the folder it is in
	nextFrom             sessionFrom                // what a relaunch opens anew, for a session that is over
	sessionShelled       string                     // the session whose name was asked for again once a shell ran in it
	sessionUsed          string                     // the session that the daemon was told is used (useSession)
	sessionNamed         string                     // the session that sessionName is of
	sessionName          string                     // this window's session's, in the status line
	folderGone           string                     // where the session was, when that is gone (LaunchOptions.FolderGone)
	noWorkspace          bool                       // another program's window: the daemon answered, and has none that is ready
	sessionDir           string                     // Options.sessionDir
	attaching            bool                       // attachSession's, under way
	attachFails          bool                       // and it failed, which was said
	attachEvery          time.Duration              // how long after a failure it is tried again
	relaunching          atomic.Bool                // set on the loop; read after it has stopped (Run, tests)
	remember             func(name string)
	installed            func() (string, error) // Options.Installed
	browser              func(context.Context, string) error
	profiler             *profiling.Profiler      // the window's monitor (Options.Profiler)
	nativeViews          func() bool              // whether the backend draws native views (--gui); tests stand in for a GUI
	docSwitch            func(on bool)            // stands in for the editor's SetRenderedDocument in tests; nil: the editor's
	renderedSet          func(on bool)            // stands in for the editor's SetRenderedEnabled in tests; nil: the editor's
	relaid               func()                   // stands in for the editor's Relayout in tests; nil: the editor's
	noteFile             func(split, file string) // told the note's file that a split shows (Options.NoteFile); nil: none
	// browserOverride stands in for finding a headless browser in tests; nil: golib's HTMLRasterizer
	browserOverride func() bool
	//lint:ignore U1000 only the window's build (-tags gui) uses it
	paneMermaid any       // the GUI pane's mermaid.js Diagrammer (mermaidjs_gui.go); nil until the pane opens
	htmlAsk     *htmlOpen // the HTML file the open question is about (OpenHTML.qml)
	// the layout's editors, and the one that is the page (pagesplit.go)
	splits []*pageSplit
	split  *pageSplit
	// awaitExit waits for a stopped daemon's process to go (waitGone); a test's daemon shares the
	// test's process, so its test waits on the daemon instead
	awaitExit  func(ctx context.Context, pid int64) bool
	where      string // the status line's "autodoc <version> · <workspace>", or why there is none
	whereState string // the connection's state in it, "" while connected (showWhere)
	epoch      uint64
	listSeq    uint64           // numbers the file list's loads; the latest wins (feature/search.go)
	listRetry  time.Duration    // the delay before the file list's next retry after a failure; 0 after a success
	files      feature.FileList // the workspace's files, as last listed (page.go)
	page       feature.Page     // the page shown, its text as last snapshotted (page.go)
	pageGen    uint64           // numbers the typing pauses; the latest wins (page.go)
	typing     bool             // typed since the page was last snapshotted: its pause is to come (page.go)

	// the workspace manager: the row under its cursor, and whether the edition offers the database
	// settings
	managerIndex int
	databases    bool

	file *openedFile // the active buffer's file (buffers.go): every h.file.x reads the page's
	// the open buffers (buffers.go): in opening order, the one shown, the most recently shown first
	// (where a close goes back to), and the last number given
	buffers    []*openBuffer
	active     *openBuffer
	bufRecent  []*openBuffer
	bufN       int
	bufferPick *feature.Pick[string] // the Buffers picker (bufferpick.go)
	// the Go-to picker's rows and its cursor (widgets.go)
	widgetRows *feature.Rows[widgetTarget]
	dockRows   *feature.Rows[widgetTarget] // App.dock, the menu bar's corner (dock.go)
	// minimized are the panels the dock hid (golib's window minimize: hidden, not closed), the decl
	// program's window collector; dockHidden are those the editor's icon hid, to show again (dock.go)
	minimized  *widgetcore.MinimizedWindows
	dockHidden []string
	dockFlash  map[string]*dockFlash // by panel: its icon flashing as it hides (dock.go)
	widgetAt   int
	tabStrip   *widgetcore.TabStrip // the GUI editor's buffer tabs, once wired; nil in the TUI (buffertabs.go)
	// the folders watched for the open files (diskwatch.go), and the driver a folder is opened with
	watches map[string]*diskWatch
	diskFS  func(dir string) (vfs.FS, error)
	// todoMoves are the latest task moves the todo feed read, oldest first, to name where a gone
	// file went (todomove.go)
	todoMoves []crew.TodoFileChange
	// openNewBuffer: File › Open's next choice opens in a buffer of its own (openPickerNewBuffer),
	// passed to that open alone (openRefWith)
	openNewBuffer bool

	// recovery (recovery.go): the folder, whether this start has offered its copies, the copies
	// still to ask about, and the one being restored once its file opens
	recoveryDir     string
	crashDir        string
	recoveryOffered bool

	// tui.gui.renderer's mirror for the next start's window (renderer.go), and what it was last written
	rendererFile, rendererMirrored string
	// tui.gui.titlebar's mirror for the next start's window, and what it was last written; titleBar:
	// this window opened without the system's title bar, so its own is in the layout (titlebar.go)
	titleBarFile, titleBarMirrored string
	titleBar                       bool

	// the Lua commands (scripts.go): the engine, and the user's folder of scripts
	scripts   *script.Engine
	scripting *scripting // the daemon's verbs in the engine: autodoc.call, autodoc.<domain> (scripting.go)
	luaDir    string
	editorDir string
	// gated Lua scripts' questions (luagate.go): those waiting, one open, and whether the store's
	// answers have been read
	luaAsks                 []luaAsk
	luaAsking, luaPrefsRead bool
	// product is the program this window is, when it is not AutoDoc, and grants its grants
	product     *Product
	grants      productGrants
	grantKeeper // where the answers about grants are kept (luagate.go)
	// launchWaiting are the plugins whose start with AutoDoc waits for the answers given to be
	// read, launchAsking those asked now (pluginlaunch.go)
	launchWaiting []launchAsk
	launchAsking  map[string]bool
	// luaShown is the grant ask whose card is open, until it is answered: a retry of it asks
	// nothing more, so one card has one answer (luaGrants.Request). onGrantAnswered, when set (a
	// test), hears each answer grantAnswered gives.
	luaShown        *luaAsk
	onGrantAnswered func(requester string, caps []string, allowed bool)
	// Lua events (luaevents.go): the change debounce's generation, the revision the last change emit
	// (or open) saw, and the mode last emitted
	luaChangeGen uint64
	// userPackages are the user's package names (lua/<name>/), loaded or failed: each reserves its
	// name against a plugin's package (luapackages.go). pluginPackages are the plugin packages
	// loaded, by script name ("plugin:<name>") → the plugin's key: autodoc.plugin.run's only
	// authority on which plugin a caller is. Both are made again with each engine.
	userPackages   map[string]bool
	pluginPackages map[string]string
	// editorSock is the socket the agents reach the page through (editorsocket.go); nil without
	editorSock     *editorSocket
	editorWait     atomic.Int64 // how long an agent's call waits for the loop, in nanoseconds; 0 is editorRequestWait, a test shortens it
	luaMode        string
	recoveryQueue  []recovered
	pendingRestore *recovered
	restoreWaiting bool       // a restore is under way: its open, or the unsaved question before it
	draft          *draftSave // the draft being named in the new-file picker, nil when none is (files.go)
	prog           progress   // the daemon's work left (progress.go)
	// the notifications (notify.go): the toasts over the page, what was posted before they were,
	// and the history
	toasts     *widgetcore.Toasts
	early      []widgetcore.Toast
	noticeLog  *feature.Notices  // the notifications kept (feature/notices.go)
	vimKeys    *widgetcore.Float // the Vim keys' card (vimkeys.go)
	findCard   *widgetcore.Box   // "finding …" and its ✕, at the page window's top right (find.go)
	findCardOn tuicore.Component // the page's window the card was put in: a rebuilt one gets it again
	findLabel  *widgetcore.Text
	// the plugins (pluginfeature.go), a feature of its own: the host syncs their catalog entries
	// when the registry is built, launches their services when the program runs, and F1 names their
	// letters (help.go), at the moments the host decides
	plugins *plugins
	// pageVersion is the page's edit count, which every Page carries (page.go: Page.Version)
	pageVersion int
	pageWidth   int // the page's width as last set: the ruler, the border, the gutter
	// helpNow is F1's text as last set; helpPosted, that a refresh of it is on its way
	helpNow    string
	helpPosted bool
	// moreFeatures follow the host's own in features(): a test's, whose keys and catalog entries
	// run in the program as any feature's do
	moreFeatures []feature.Feature
	backend      tuicore.Backend // Options.Backend: the window's, for the GUI's streams
	// relationViews are the GUI's GlobeMap and Mindmap (relationviews_gui.go); none in a terminal
	relationViews []feature.Feature
	graphUserFile string // graph.toml beside the config: the user's groups and palette (graphconf.go)
	cfgDir        string // the folder beside the config (lua/, plugins/, themes/): a gated call's protect (authority.go)
	// invoking is a gated script's key or row running its line, for authorityNow; nil otherwise
	invoking *authority
	// wsLeft is closed when the TUI leaves the workspace in use (enter, or none served): work a
	// gated script queued there is refused once it would run (authority.go)
	wsLeft chan struct{}

	mu   sync.Mutex
	errs []error // handler errors, returned by Run
	// keptShown is each error text keep has notified, shown once (h.mu)
	keptShown map[string]bool
}

// Options are what New needs from the program around it.
type Options struct {
	// Product runs the host as another program than AutoDoc (product.go); nil is AutoDoc.
	Product *Product
	// Backend is the one the App runs on (Launch's): under --gui the window's (golib gui.Backend),
	// whose streams the GUI's live views draw through (globemap_gui.go). nil in a test of its own.
	Backend tuicore.Backend
	// About replaces Help › About's text entirely; "" is AutoDoc's, from AboutInfo.
	About string
	// AboutInfo is what Help › About lists: the version and its date, the config and the daemon's
	// log, the plugins (the daemon's socket is the session's).
	AboutInfo AboutInfo
	// GUI is set when the UI runs in a window (--gui): its theme is kept apart from the
	// terminal's (gui.theme), sepia until one is chosen.
	GUI bool
	// App are options for the tui.App: the backend, above all.
	App []tuicore.AppOption
	// Dev is a directory holding main.qml, dialogs/ and views/ (this package's qml/). Set, the QML is
	// read from there and followed as it is edited.
	Dev string
	// Layout replaces main.qml; nil means the embedded one. A test runs another theme's import.
	Layout []byte
	// Workspace is the one to open (autodoc --ui <name>); "" opens the first served.
	Workspace string
	// Remember, when set, is told each workspace the TUI enters, so the next start can open it.
	Remember func(name string)
	// Installed, when set, is the version of the autodoc a restart would start (the binary on
	// disk, which an update replaces while the daemon runs).
	Installed func() (string, error)
	// InstallRecord reads install-autodoc.sh's record, for About's Update (update.go); nil reads
	// $XDG_STATE_HOME/autodoc/install.toml (install.Current). Tests stand in for it.
	InstallRecord func() (install.Record, bool, error)
	// Profiler is the window's memory monitor (--profile's), which System › Profiling starts and
	// stops; nil: the menu says this program has none.
	Profiler *profiling.Profiler
	// Plugins is where the Plugins menu finds plugins (plugins.go); its zero value finds none.
	Plugins Plugins
	// Registrations are this binary's own
	// (docs/decisions/search.md#registered-chunkers-and-derivers): a daemon reporting a strict
	// subset of them is offered a restart as this build (registrations.go). The zero value is the
	// community build's.
	Registrations registrations.Tables
	// AgentDir is where the agent terminal's agents work, a folder a workspace (agent.go); "" is
	// one under the system's temporary folder.
	AgentDir string
	// RecoveryDir is where unsaved work is kept when AutoDoc ends without being asked to, and offered
	// back at the next start (recovery.go); "" keeps nothing.
	RecoveryDir string
	// RendererFile is where tui.gui.renderer is mirrored for the next start's window, which opens
	// before the store is read (renderer.go); "" mirrors nothing.
	RendererFile string
	// TitleBarFile is where tui.gui.titlebar is mirrored for the next start's window, as RendererFile
	// is (titlebar.go); "" mirrors nothing.
	TitleBarFile string
	// TitleBar is set when the window opened without the system's title bar: the layout gets AutoDoc's
	// own, at its top (titlebar.go). Only a window (GUI) draws it.
	TitleBar bool
	// CrashDir is where a contained panic's crash log goes, and a fatal one's report (crash.go); ""
	// writes none, the notice still said.
	CrashDir string
	// LuaDir holds the user's Lua commands, every *.lua in it (scripts.go); "" loads only AutoDoc's
	// own.
	// EditorDir is where the TUI's editor socket for its agents goes (editorsocket.go); "" for none.
	EditorDir string
	LuaDir    string
	// ConfigPath is the config file the TUI runs on: the agent's autodoc runs on it too, so it
	// reaches the TUI's store (agent.go). "" is the default config.
	ConfigPath string
	// ThemeDir holds the user's complete Theme files beside config.toml. Empty offers built-ins only.
	ThemeDir string
	// KeymapFile is the user's key-mapping scheme (golib's tui/keymap), keymap.xml beside config.toml:
	// it moves any key by its command's id, and is followed while the program runs. A missing file
	// is no scheme. "" for none.
	KeymapFile string
	// ProgramOptions come after the program's own options (options): a build's choice of how
	// the document runs, such as tuidecl.WithStyle for the window's native widgets. nil: none.
	ProgramOptions []tuidecl.ProgramOption
	// NoteFile is told, as a document opens and before its text reaches the editor of split, the file on
	// disk of a note read as Markdown, or "" for any other document: a window build's Rendered view
	// draws the note's embeds from it. nil: nothing is told.
	NoteFile func(split, path string)
	// NoteTranslator is told the host's trf as the host is made: a window build's Rendered view
	// composes its notices with it, in the UI's language. nil: nothing is told.
	NoteTranslator func(trf func(id string, args ...any) string)
	// Fonts are the window's fonts (--gui's backend); nil in a terminal. FontFamilies lists the
	// installed families, and DefaultCellFont is the cell font the window draws in by default.
	Fonts           FontControl
	FontFamilies    func(mono bool) []string
	DefaultCellFont string
	// Chart draws a Vega-Lite spec as inline SVG in the page Open in browser writes, as --export does
	// (core/export Options.Chart). The pane itself keeps the spec: its HTMLView draws a vega-lite
	// block as a chart in cells. nil: the browser's page keeps the spec too.
	Chart func(spec []byte, theme string) (svg string, err error)

	// seams are the program's waits, addresses and test hooks (seams.go); nil is defaultSeams. The
	// host copies them as it is made.
	seams *seams
	// work is the session whose own process the agents live in (EnvSessionHost); nil: the window's
	work *workSession
	// sessionDir is the state directory, where the sessions' processes are found; "" finds none.
	sessionDir string
}

// New builds the program over session. Nothing runs, and nothing dials, until Run.
func New(session *Session, opt Options) (*Host, error) {
	h := newHost(session, opt)
	p, err := tuidecl.NewProgram(h.options(opt)...)
	if err != nil {
		return nil, err
	}
	if err := h.attach(p); err != nil {
		return nil, errors.Join(err, p.Tree().Destroy())
	}
	return h, nil
}

func newHost(session *Session, opt Options) *Host {
	ctx, cancel := context.WithCancel(context.Background())
	h := &Host{product: opt.Product, session: session, seams: defaultSeams, ctx: ctx, cancel: cancel, about: opt.About, aboutInfo: opt.AboutInfo, dev: opt.Dev,
		ws: opt.Workspace, remember: opt.Remember, installed: opt.Installed, installRecord: opt.InstallRecord, profiler: opt.Profiler, ownTables: opt.Registrations, recoveryDir: opt.RecoveryDir, rendererFile: opt.RendererFile, titleBarFile: opt.TitleBarFile, titleBar: opt.TitleBar, crashDir: opt.CrashDir, luaDir: opt.LuaDir, editorDir: opt.EditorDir,
		awaitExit:       awaitExit,
		browser:         opener.Open,
		wsLeft:          make(chan struct{}),
		watches:         map[string]*diskWatch{},
		diskFS:          localDisk,
		wsProviders:     tuidecl.NewListModel("key", "label"),
		kbTypes:         tuidecl.NewListModel("key", "label"),
		cellFontModel:   fontModel(),
		termFontModel:   termFontModel(),
		proseFontModel:  fontModel(),
		fonts:           opt.Fonts,
		families:        opt.FontFamilies,
		defaultCellFont: opt.DefaultCellFont,
		chart:           opt.Chart,
		noteFile:        opt.NoteFile,
		vectors:         feature.NewRows(tuidecl.NewListModel("key", "state", "model", "dims", "vectors", "f32", "bits", "keys", "total"), vectorRowOf),
		jumps:           editor.NewJumpList(0),
		prefs:           defaultPrefsFor(opt.GUI),
		gui:             opt.GUI,
		backend:         opt.Backend,
		panelOpen:       map[string]bool{},
		revisionOf:      map[string]int{},
		workspaces:      feature.NewRows(tuidecl.NewListModel("key", "label"), workspaceRowOf),
		managed:         feature.NewRows(tuidecl.NewListModel("key", "name", "state", "root"), managedRowOf),
	}
	if h.product != nil {
		h.changeGrants, h.grantsOf = h.changeProductGrants, func() string { return h.grants.store }
	}
	if opt.seams != nil {
		h.seams = *opt.seams // a copy: nothing the caller changes later reaches this program
	}
	h.seams.ownHooks() // its own copies of the hooks an agent's start reads off the loop
	h.themeCatalog = usertheme.Open(opt.ThemeDir)
	if opt.NoteTranslator != nil {
		opt.NoteTranslator(h.trf)
	}
	// buffer 1 is the page from the start; attach gives it the editor's own buffer
	first := h.newBuffer()
	first.buf = nil
	h.active, h.file, h.bufRecent = first, &first.file, []*openBuffer{first}
	h.split = newPageSplit(firstSplit, first)
	h.splits = []*pageSplit{h.split}
	h.noticeLog = feature.NewNotices(core{h})
	h.recent = explorer.NewRecent(core{h})
	h.tiles = newTiles(core{h})
	h.explorer = explorer.NewExplorer(core{h})
	h.ai = searchsetup.NewAIModels(core{h})
	h.outline = explorer.NewOutline(core{h})
	h.rel = relations.NewRelated(core{h})
	h.searchPick, h.openPick, h.newPick = h.newSearchPick(), h.newOpenPick(), h.newNewPick()
	h.bufferPick = h.newBufferPick()
	h.widgetRows = newWidgetRows()
	h.dockRows = h.newDockRows()
	h.minimized = widgetcore.NewMinimizedWindows()
	h.reloadCards = func(src []byte, sources map[string]any) (decl.Result, error) {
		return h.p.ReloadWithSources(src, sources)
	}
	h.terminals = newTerminals(unboundPanelHost(core{h}))
	if opt.Product != nil {
		h.terminals.folder = h.folder
	}
	h.terminals.startLua = h.startLuaShell
	h.terminals.shellSpawn = h.shellSpawnSeam
	h.agents = agents.NewAgents(unboundPanelHost(core{h}), &h.seams, opt.AgentDir, opt.ConfigPath)
	hooks := crew.HostHooks{
		Tells:       true,
		OnClaim:     func() { h.crewInbox.RecheckFallbacks() }, // the scope changed hands: what waited for a host may not
		OnTodoFiles: h.todoFilesChanged,
	}
	h.sessionDir = opt.sessionDir
	h.layoutEvery = layoutEvery
	h.attachEvery = attachEvery
	if h.work = opt.work; h.work != nil { // the agents live in a session's own process (worksession.go)
		h.seams.agentHosted, h.terminals.work = h.work.run, h.work
		h.work.ended = func(err error) { core{h}.Post(func() { h.endedSession(err) }) }
		h.work.edit = h.sessionEdit
		h.agents.GoOn = sessionCore{core{h}, h.work}.SessionGoesOn
		h.work.joined = func() { core{h}.Post(h.joinedSession) }
		h.agents.Untabbed = func(codename string) (agents.RunningAgent, bool) {
			if r := h.work.untabbed(codename); len(r) > 0 {
				return r[0], true
			}
			return agents.RunningAgent{}, false
		}
		h.crew = crew.NewHost(sessionCore{core{h}, h.work}, h.seams.env, opt.AgentDir, hooks)
	} else {
		h.crew = crew.NewHost(core{h}, h.seams.env, opt.AgentDir, hooks)
	}
	h.agents.Crew = h.crew
	h.crewInbox, h.inboxView = crew.NewInbox(core{h}, h.agents.RaiseSession, h.crew.TookJob)
	h.grantsView = crew.NewGrantsView(core{h}) // one for the program: the registry is built again, the dialog is not
	if opt.Product != nil {
		h.cfgDir = opt.Product.ConfigDir
		h.graphUserFile = filepath.Join(h.cfgDir, "graph.toml")
		h.seams.offerAgentSetup = false // it starts no agent yet
	} else if opt.ConfigPath != "" {
		h.graphUserFile = filepath.Join(filepath.Dir(opt.ConfigPath), "graph.toml")
		// absolute: the daemon refuses a gated call whose protect is relative, rather than protect nothing
		h.cfgDir = filepath.Dir(opt.ConfigPath)
		if abs, err := filepath.Abs(h.cfgDir); err == nil {
			h.cfgDir = abs
		}
	}
	h.agents.EditorPath = h.editorSocketPath // AUTODOC_EDITOR for the agents it starts
	h.cands = newCandidates(core{h})
	h.plugins = newPlugins(core{h}, &h.seams, opt.Plugins)
	h.plugins.cands = h.cands
	h.plugins.folderReadWait, h.plugins.readGit = h.seams.folderReadWait, h.seams.pluginGit
	h.plugins.scriptsChanged = func() {
		if err := h.reloadScripts(); err != nil {
			h.notify(h.trf("autodoc.notice.app.the_lua_scripts_were_not_reloaded", err.Error()))
		}
	}
	return h
}

// attach binds the host to the program built from its options (by New, or by a test running the
// same options), finds the one widget it reaches into, and connects once the program runs.
func (h *Host) attach(p *tuidecl.Program) error {
	h.p = p
	h.minimized.Observe(h.panelsHiddenChanged) // the dock dims a hidden panel (dock.go)
	var ok bool
	if h.editor, ok = tuidecl.FindAs[editorWidget](p, h.split.id); !ok {
		return fmt.Errorf("main.qml declares no Editor with id: %s", h.split.id)
	}
	if h.product != nil {
		for _, id := range productDialogs {
			if c, _ := h.p.Find(id); !isDialog(c) {
				return fmt.Errorf("main.qml declares no dialog with id: %s", id)
			}
		}
	}
	h.core = h.editor.Core()
	h.split.editor, h.split.core = h.editor, h.core
	h.showMarks()
	h.active.buf = h.core.Buffer()     // buffer 1 is what the editor shows already
	h.core.SetJumps(h.jumps, h.jumpTo) // Ctrl+O and Ctrl+I walk the one list (navigation.go)
	h.core.SetFindHost(h.starFind)     // * and # are the page's find (find.go)
	h.core.SetJumpView(h.jumpView)
	startRendered(h.editor) // the page opens in its Rendered view (rendered_gui.go, rendered_term.go)
	h.core.SetHighlightOverlay(func(line string, semantic []highlight.Span) []highlight.Span {
		return markedSpans(&h.findMarks, line, semantic)
	})
	if h.cat != nil {
		h.cat.Changed = h.commandsChanged // F1 lists the commands as they come and go (help.go)
	}
	h.cat.Attach(h.core)             // the catalog's verbs on the command line: find is the page's (feature/catalog.go)
	h.core.SetOnEscape(h.escapeFind) // Esc in the page ends its find (find.go)
	h.loadScripts()                  // the Lua commands: AutoDoc's own, then the user's (scripts.go)
	h.startEditorSocket(h.editorDir) // the page as the agents' tools (editorsocket.go)
	h.core.SetTableEditing(true)     // the untitled draft is Markdown; readPage decides for a file
	h.installEditorMenu()            // the stock rows, then related documents and back
	h.linkPage()                     // a raw HTML file's page opens its links as the preview pane does
	p.Post(h.attachToasts)
	p.Post(h.attachVimKeys)
	p.Post(h.attachFindChip)
	p.Post(h.syncBufferTabs) // the page's tabs from the start, buffer 1's, its ≡ and its + with them
	// Layout › on the explorer's and the todos' tabs (tilelayout.go)
	p.Post(h.attachTabViewMenus)
	p.Post(h.keysChanged) // the user's keymap.xml, read as the program was built: the cards name its keys
	p.Post(func() {       // the first draft, with the host whole and on its loop; before the store is asked, so before Started
		h.tellsBuffers = true
		h.tellBuffers(nil)
	})
	p.Post(h.start)
	if h.folderGone != "" {
		p.Post(func() { h.notify(h.trf("autodoc.crew.session_folder_gone", h.folderGone)) }) // with a daemon or without
	}
	if h.work != nil && h.crewless() { // with a crew, the claim attaches once there is a daemon
		p.Post(h.attachSession)
	}
	p.Post(func() {
		for _, err := range h.themeCatalog.Problems {
			h.notify(err.Error())
		}
	})
	p.Post(h.plugins.launchServices)
	return nil
}

// options are everything the program is. New builds from them, the QML check lints them, and every
// test runs them: a program assembled twice is two programs.
func (h *Host) options(opt Options) []tuidecl.ProgramOption {
	var opts []tuidecl.ProgramOption
	var src []byte
	if opt.Dev != "" {
		src, _ = os.ReadFile(filepath.Join(opt.Dev, "main.qml"))
		files := local.DirFS(opt.Dev) // a save may replace or delete a file the poll is reading
		// main.qml with the card plugins' panels written in, on every reload (pluginpanels.go)
		opts = append(modulesFrom(files, h.embeddedThemes()), tuidecl.Layout(cardFS{FS: files, pl: h.plugins, layout: h.windowLayout}, "main.qml"),
			tuidecl.HotReload(tuidecl.OnReloadError(h.themeReloadError), tuidecl.OnReload(func(decl.Result) { h.reloaded(h.hotReloadedLayout()) })))
	} else {
		src = opt.Layout
		if src == nil {
			src = MainQML(opt.GUI)
		}
		h.layoutBase = h.windowLayout(src)           // the GUI's relation views and its own title bar (titlebar.go)
		src = h.plugins.withCardPanels(h.layoutBase) // a panel for each card plugin found (pluginpanels.go)
		opts = append(modulesFrom(h.embeddedQML(), h.embeddedThemes()), tuidecl.LayoutSource("main.qml", src))
		// Names added later require a restart; with no registered user modules and no key file
		// there is nothing mutable to follow, so the normal built-in-only UI keeps no poller. A key
		// file is followed from its first save, so its directory being named is enough.
		if opt.KeymapFile != "" || opt.ThemeDir != "" && len(h.themeNames()) > len(themeNames) {
			opts = append(opts, tuidecl.HotReload(tuidecl.OnReloadError(h.themeReloadError), tuidecl.OnReload(func(decl.Result) { h.reloaded(h.hotReloadedLayout()) })))
		}
	}
	if h.product != nil && h.product.Translations != nil {
		opts = append(opts, tuidecl.Translations(tuidecl.Static(h.product.Translations), ".", h.product.Name))
	}
	if opt.ThemeDir != "" {
		opts = append(opts, tuidecl.Themes(h.themeCatalog.Files(), ".", "autodoc.theme", moduleVersion))
	}
	h.layoutSrc = src
	h.theme = themeOf(src)
	if err := h.assembleFeatures(h.features()...); err != nil {
		panic(err) // two features naming one source or command: a build that cannot start
	}
	h.cat = h.reg.Catalog
	h.cat.Tr = h.trOr                                             // the command line's help in the UI's language (language.go)
	h.cat.Gated = func() bool { return h.authorityNow().gated() } // a user-only entry is refused to a gated script's run (authority.go)
	cmds, err := h.keys.Commands()
	cmds = append(cmds, h.leftOutKeys(cmds)...)
	if err != nil {
		panic(err) // the registry's check refuses it first: a build that cannot start
	}
	opts = append(opts, tuidecl.KeyCommands(cmds...))
	if opt.KeymapFile != "" {
		opts = append(opts, tuidecl.Keymap(local.DirFS(filepath.Dir(opt.KeymapFile)), filepath.Base(opt.KeymapFile)))
	}
	h.plugins.syncPluginEntries() // the plugins found at newHost, now that there is a catalog
	h.plugins.refreshPlugins()
	opts = append(opts,
		tuidecl.Highlighters(h.searchDefinition(), highlight.Definition{Name: "Plain text", Highlighter: highlight.HighlighterFunc(func(string, highlight.State) ([]highlight.Span, highlight.State) { return nil, 0 })}),
		tuidecl.Sources(h.reg.State),
		tuidecl.Handlers(h.reg.Handlers),
		tuidecl.AdapterOptions(tuidecl.WithWindowCollector(h.minimized)), // the panels the dock hides (dock.go)
		tuidecl.ErrorSink(h.keep),
		tuidecl.Types(feature.NoteRendererType), // the note editor's renderer (feature/noterenderer.go)
		tuidecl.Types(h.plugins.cardType()),     // a card plugin's view in its panel (pluginpanels.go)
		tuidecl.Types(h.relationViewTypes()...), // the GUI's GlobeMap and Mindmap views (relationmap.go)
		tuidecl.Types(h.titleBarTypes()...),     // the window's own title bar, when it has one (titlebar.go)
		// The file dialogs read the local disk, not the daemon's: same machine, so the daemon adds
		// nothing to a listing. Off the loop, so a slow mount cannot hold it; golib's local disk
		// (os.DirFS at "/"; on Windows every drive, its paths Windows' own), not vfs/local, whose
		// root refuses an absolute link and lists every link as a file.
		tuidecl.Files(dialogDisk()),
		// The too-small screen's Quit is AutoDoc's own, which asks before unsaved changes are lost;
		// the caller's options come after, and may set another.
		tuidecl.AppOptions(append([]tuicore.AppOption{tuicore.WithQuit(h.quitOutside), tuicore.WithOnStopping(h.stopping),
			// one failing command never takes AutoDoc down; a panic golib will not contain ends Run with
			// it, so the unsaved work is kept and a report written (crash.go)
			tuicore.WithHandlerRecover(h.contained), tuicore.WithPanicPolicy(tuicore.PanicReturn)}, opt.App...)...),
	)
	return append(opts, opt.ProgramOptions...)
}

// rejoinAgents gives the session's running agents their tabs, once the window has the session and has
// read their profiles, whichever comes last. The preferences are read again at each change, so the
// shells that wait for the terminal panel are told of once an attach, when the session's layout is known and
// did not open it.
func (h *Host) rejoinAgents() {
	if h.work != nil && h.luaPrefsRead {
		h.work.rejoin(h.agents.Rejoin)
		if w, n := h.work.waitingShells(); n > 0 {
			if h.panelOpen["terminal"] {
				h.terminals.rejoin(false)
			} else if h.layoutKnown && h.work.shellsSaid != w {
				h.work.shellsSaid = w
				if n == 1 {
					h.notify(h.tr("autodoc.crew.session_shell"))
				} else {
					h.notify(h.trf("autodoc.crew.session_shells", n))
				}
			}
		}
	}
	h.layOut()
}

// stopping is the program's end beginning, before a terminal is closed: agents that live in a
// session's own process are let go of first, so closing their terminals ends none.
func (h *Host) stopping() {
	if h.work != nil && !h.work.ends() {
		h.work.leave()
	}
	h.reg.Stopping()
}

// stopped is each feature's end, after the loop. A session that the user didn't end is let go before it,
// also when the loop ended with no word (a panic): what is cleared up then is this window's alone.
func (h *Host) stopped() {
	if h.work != nil && !h.work.ends() {
		h.work.leave()
	}
	h.reg.Stopped()
	h.endWork()
}

// Run runs the program until it quits; the session and every background call end with it.
func (h *Host) Run(ctx context.Context) error {
	defer h.cancel()
	defer h.session.Close()
	defer h.stopped() // after the loop: what each feature started stopped, bounded, before the session ends
	h.sayLastCrash()
	h.sayNoSession()
	var err, keepErr error
	withStackRoom(func() { // a fault on the loop is a panic to contain, or to end on with the work kept
		err = h.p.Run(ctx)
		keepErr = h.ended(err)
	})
	if h.scripts != nil {
		h.scripts.Close()
	}
	if h.editorSock != nil {
		h.editorSock.stop()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.relaunching.Load() { // About's Update, then Restart now (update.go)
		return errors.Join(append([]error{h.relaunched(), err, keepErr}, h.errs...)...)
	}
	return errors.Join(append([]error{err, keepErr}, h.errs...)...)
}

// keep records a handler's error for Run, and shows it: a notification, once for each error's
// text in this session, so one asked again and again does not flood them. Run still returns every
// one. For what the user asked for; a background path records instead.
func (h *Host) keep(err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	h.mu.Lock()
	h.errs = append(h.errs, err)
	first := !h.keptShown[msg]
	if first {
		if h.keptShown == nil {
			h.keptShown = map[string]bool{}
		}
		h.keptShown[msg] = true
	}
	h.mu.Unlock()
	if first && h.p != nil {
		h.p.Post(func() { h.notify(h.trf("autodoc.notice.app.something_went_wrong", msg)) })
	}
}

// record keeps an error for Run without a notification, for the background paths: a source
// projected on a daemon event or a status change, the preferences applied again on each connection.
// A notice there is one the user did not cause, and it would come back with every reconnect.
func (h *Host) record(err error) {
	if err == nil {
		return
	}
	h.mu.Lock()
	h.errs = append(h.errs, err)
	h.mu.Unlock()
}
