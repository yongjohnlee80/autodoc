package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/crew"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/golib/parse/qml"
	tuicore "github.com/yongjohnlee80/golib/tui"
	"github.com/yongjohnlee80/golib/tui/keymap"
	widgetcore "github.com/yongjohnlee80/golib/tui/widget/core"
)

// Product is what differs when another program runs AutoDoc's UI.
type Product struct {
	// Name is the hello's name and the word before an error; the grants the daemon keeps for the
	// program are kept under it (productgrants.go).
	Name  string
	Title string // the window's title and Help › About's
	// Autodoc is the installed autodoc, by absolute path, and AutodocConfig its config file (""
	// is its default). This program never reads that config.
	Autodoc, AutodocConfig string
	// Needs is the first release of AutoDoc that serves this program, "v0.3.20" say: who has an older one
	// is told it in place of a protocol's number. "" is a program that doesn't say.
	Needs string
	// ConfigDir, absolute, holds the program's plugins/, lua/, themes/, keymap.xml and graph.toml:
	// the folder a gated script may not write. StateDir holds what the UI keeps between runs.
	ConfigDir, StateDir string
	// Project answers the folder the window shows now, absolute; "" is none. The host asks at each use:
	// a terminal's start folder, a relative :open. The program moves it while it runs, and then calls
	// Core.ProjectMoved. nil is a program with no project.
	Project func() string
	// KB answers the workspace chosen as the KB of the project in the window, "" for none. The window
	// asks for it at its start, and compares the one it entered with it, to say a fallback. nil is a
	// program that keeps no such choice.
	KB func() string
	// KBChosen is told when the user picks a KB in the picker, the one already in use included.
	// KBRenamed is told when the KB in use is renamed, by this window or by another client. An error
	// either answers is shown.
	KBChosen  func(name string) error
	KBRenamed func(from, to string) error
	// Sessions is whether the window's terminals live in a session, a process of this program's own binary
	// that goes on without the window. Its main then calls app.ProductSession before anything else.
	Sessions bool
	// Features follow the host's own, made once the host can lend a Core.
	Features func(feature.Core) []feature.Feature
	// SignColumn shows the column of signs left of the page's text, for a program whose features set them
	// (feature.GutterMark).
	SignColumn bool
	// Splits is whether the page can be split into several editors side by side (splits.go).
	Splits bool
	// Translations holds the program's own text, one <Name>_<language>.xml for each language, as
	// AutoDoc's qml/i18n holds its. It is read once. nil is a program with none.
	Translations fs.FS

	// env is what the installed autodoc runs in, for the cells; nil is this process's
	env []string
	// cutOffs are its session's runs of it that were made once more (productSession)
	cutOffs *cutOffs
}

// cutOffs counts the runs of the installed autodoc that ended without a word and were made once more: each
// went well in the end, so Help › About is the only place that tells of them.
type cutOffs struct {
	mu   sync.Mutex
	n    int
	last time.Time
}

func (c *cutOffs) add() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n, c.last = c.n+1, time.Now()
}

// so is how many there were and when the last was; none for the nil cutOffs, of a program with no session.
func (c *cutOffs) so() (n int, last time.Time) {
	if c == nil {
		return 0, time.Time{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n, c.last
}

// valid is why p cannot run the UI; nil when it can. Its folders are absolute, since the window's
// working directory is no part of what a program says; the bound a gated script is held to is one
// of them.
func (p *Product) valid() error {
	switch {
	case p.Name == "" || p.Title == "":
		return errors.New("a program that runs this UI gives its name and its title")
	case strings.HasPrefix(p.Name, "autodoc"):
		return fmt.Errorf("the name %q is AutoDoc's own", p.Name)
	}
	for what, dir := range map[string]string{"Autodoc": p.Autodoc, "ConfigDir": p.ConfigDir, "StateDir": p.StateDir} {
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("%s is %q, not an absolute path", what, dir)
		}
	}
	return nil
}

// MainQML is AutoDoc's own layout, for another program that adds to it (LaunchOptions.Layout), in the
// theme AutoDoc starts in: a window's (window), or a terminal's. The bytes are the caller's.
func MainQML(window bool) []byte {
	if window {
		return themeImport.ReplaceAll(layout, []byte("import autodoc.theme."+defaultGUITheme+" "+moduleVersion))
	}
	return slices.Clone(layout)
}

// productDialogs are the dialogs another program's layout must declare beside the page: the one a
// yes-or-no question is asked in, which would wait for ever unseen, and the one that says why the
// daemon refuses the program.
var productDialogs = []string{"confirm", "mismatch"}

// isDialog is whether c is a Dialog's widget, by what golib's Window needs of one: the overlay it
// opens over, and what runs once it has closed. Another widget of the same id would never show a
// question, whose asker then waits for good.
func isDialog(c tuicore.Component) bool {
	_, ok := c.(interface {
		SetOverlay(host *widgetcore.OverlayHost, afterClose func())
	})
	return ok
}

// lastWorkspace is where a program's window keeps the workspace it last entered.
func lastWorkspace(stateDir string) string { return filepath.Join(stateDir, "last-workspace") }

// editorFolder is the folder in the state directory that the editor's socket is in (editorsocket.go).
const editorFolder = "editor"

// launchFolders are the folders and files the host is given: configDir holds what the user writes,
// stateDir what the UI keeps.
func launchFolders(o Options, configDir, stateDir string) Options {
	o.AgentDir = filepath.Join(stateDir, "agent")
	o.RecoveryDir = filepath.Join(stateDir, "recovery")
	o.CrashDir = filepath.Join(stateDir, "crash")
	o.EditorDir = filepath.Join(stateDir, editorFolder)
	o.RendererFile = filepath.Join(stateDir, guiRendererName)
	o.TitleBarFile = filepath.Join(stateDir, guiTitleBarName)
	o.LuaDir = filepath.Join(configDir, "lua")
	o.ThemeDir = filepath.Join(configDir, "themes")
	o.KeymapFile = filepath.Join(configDir, "keymap.xml")
	return o
}

// productOptions is o for p: its folders and its name. Launch and the cells both use it, so a
// cell's host is never set up another way than a program's.
func productOptions(o Options, p *Product) Options {
	o = launchFolders(o, p.ConfigDir, p.StateDir)
	o.Product, o.ConfigPath = p, p.AutodocConfig
	o.Plugins.Dir, o.Plugins.LogDir = filepath.Join(p.ConfigDir, "plugins"), filepath.Join(p.StateDir, "plugins")
	last := lastWorkspace(p.StateDir)
	if o.Workspace == "" && p.KB != nil {
		o.Workspace = p.KB()
	}
	if o.Workspace == "" {
		if b, err := os.ReadFile(last); err == nil {
			o.Workspace = strings.TrimSpace(string(b))
		}
	}
	// a convenience for the next start: nothing depends on it being written
	o.Remember = func(name string) { _ = os.WriteFile(last, []byte(name+"\n"), 0o600) }
	return o
}

// The arguments a session's process of another program is started with: what app.ProductSession reads.
const (
	SessionHostFlag    = "--session-host"
	SessionStateFlag   = "--session-state"
	SessionAutodocFlag = "--session-autodoc"
	SessionConfigFlag  = "--session-config"
)

// workSession is p's session id, whose process p's own binary runs; nil when p has no sessions.
func (p *Product) workSession(id string) (*workSession, error) {
	if !p.Sessions {
		return nil, nil
	}
	choose := id == "" || id == AskSession
	fresh := choose || id == FreshSession
	if fresh {
		id = sessionhost.NewID()
	}
	if err := sessionhost.CheckID(id); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return &workSession{id: id, fresh: fresh, stateDir: p.StateDir, product: p.Name, choose: choose, start: func(ctx context.Context, id string) error {
		args := []string{SessionHostFlag, id, SessionStateFlag, p.StateDir, SessionAutodocFlag, p.Autodoc}
		if p.AutodocConfig != "" {
			config, err := filepath.Abs(p.AutodocConfig) // the process works in a folder of its own
			if err != nil {
				return err
			}
			args = append(args, SessionConfigFlag, config)
		}
		return sessionhost.Start(ctx, sessionhost.Launch{Exe: exe, Args: args, StateDir: p.StateDir, Session: id, Product: p.Name})
	}}, nil
}

// The daemon is asked for again after findAgain, and twice as long after each time that led to none, or to
// one that doesn't serve this program, up to findSeldom: each time is a run of the installed autodoc. One
// that was not asked for again within findHeld of when it could be was connected to: it starts over.
const (
	findAgain  = 2 * time.Second
	findSeldom = time.Minute
	findHeld   = 10 * time.Second
)

// errAskedJustNow is a daemon looked for again too soon.
var errAskedJustNow = errors.New("the installed autodoc was asked where its daemon is just now")

// FindDaemon finds the daemon of the installed autodoc bin, and starts none: what a session's process,
// which may wait for one for days, has as its finder. Asked too soon it answers as it did.
func FindDaemon(bin, config string) func(context.Context) (client.Found, error) {
	return seldom(func(ctx context.Context) (client.Found, error) {
		ctx, cancel := context.WithTimeout(ctx, installedAsk)
		defer cancel()
		out, err := installedAutodoc{bin: bin, config: config}.run(ctx, "--print-daemon")
		if err != nil {
			return client.Found{}, err
		}
		return foundOf(out)
	}, time.Now)
}

func seldom(find func(context.Context) (client.Found, error), now func() time.Time) func(context.Context) (client.Found, error) {
	var mu sync.Mutex
	var next time.Time // zero before the first
	var last error
	wait := findAgain
	return func(ctx context.Context) (client.Found, error) {
		mu.Lock()
		defer mu.Unlock()
		if now().Before(next) {
			return client.Found{}, cmp.Or(last, errAskedJustNow)
		}
		if now().After(next.Add(findHeld)) {
			wait = findAgain
		}
		f, err := find(ctx)
		last, next, wait = err, now().Add(wait), min(2*wait, findSeldom)
		return f, err
	}
}

// installed is the autodoc p runs on.
func (p *Product) installed() installedAutodoc {
	return installedAutodoc{bin: p.Autodoc, config: p.AutodocConfig, env: p.env}
}

// ProductClient is a connection to the daemon p runs on, for a command of p's that opens no window.
func ProductClient(p *Product) *client.Session { return productSession(p) }

// productSession is p's session: its own name, held to this build's protocol, its daemon named by
// the installed autodoc.
func productSession(p *Product) *Session {
	if p.cutOffs == nil {
		p.cutOffs = new(cutOffs)
	}
	installed := p.installed()
	installed.cutOff = p.cutOffs.add
	return NewSession("", nil).As(p.Name).NoOlder().UseFinder(installed.daemon)
}

// title is the program's title: p's, or AutoDoc's for the nil Product.
func (p *Product) title() string {
	if p == nil {
		return "AutoDoc"
	}
	return p.Title
}

// leftOut is a feature another program's window does without. A layout and the preferences may name
// what it publishes, AutoDoc's own layout does, so its sources stay at their first values, its
// preferences are read as they are, and its panel keeps a place that nothing opens. Its commands do
// nothing. None of the rest is the program's: no key, no entry in the command catalog, and it is told
// of no connection, event, start or end.
type leftOut struct{ f feature.Feature }

func (l leftOut) Name() string { return l.f.Name() }

func (l leftOut) State() map[string]any {
	st := l.f.State()
	if k, ok := l.f.(feature.Keyed); ok {
		for _, c := range k.Cards() { // a card no key opens: its body, which a layout's dialog names
			st[feature.TextSource(c.ID)] = ""
		}
	}
	return st
}

// leftOutKeys declares the key commands of what is left out, each with no key: the views a layout
// shares with AutoDoc's, SPC's card among them, name them, and an id no one declares stops a layout.
// declared are the window's own: a set of keys adds the dialogs' to every answer.
func (h *Host) leftOutKeys(declared []keymap.Command) []keymap.Command {
	if h.product == nil {
		return nil
	}
	var out []keymap.Command
	for _, f := range []feature.Feature{h.agents, h.crew, h.crewInbox, h.inboxView} {
		if k, ok := f.(feature.Keyed); ok {
			cmds, _ := feature.Keyset{Keys: k.Keys()}.Commands() // AutoDoc's own window checks them (KeyCatalog)
			for _, c := range cmds {
				same := func(d keymap.Command) bool { return d.ID == c.ID }
				if !slices.ContainsFunc(declared, same) && !slices.ContainsFunc(out, same) {
					c.Keys = nil
					out = append(out, c)
				}
			}
		}
	}
	return out
}

func (l leftOut) Commands() map[string]feature.Command {
	all := l.f.Commands()
	for name, c := range all {
		c.Run = func([]qml.SpecValue) error { return nil }
		all[name] = c
	}
	return all
}

func (l leftOut) Prefs() []feature.PrefSpec {
	switch l.f.(type) {
	case *agents.Agents:
		return agents.AgentPrefRows(nil) // with no agents to tell of a change
	case *crew.Inbox:
		return crew.BellRows()
	}
	return nil
}

func (l leftOut) Panels() []feature.PanelSpec {
	if _, ok := l.f.(*agents.Agents); ok {
		return []feature.PanelSpec{agents.AgentPanelSpec()}
	}
	return nil
}

// notAProducts is whether f is a feature another program's window leaves out: the agents and their crew,
// whose scopes and mail are AutoDoc's windows', and the sessions when it has none.
func (h *Host) notAProducts(f feature.Feature) bool {
	return f == feature.Feature(h.agents) || f == feature.Feature(h.crew) || f == feature.Feature(h.crewInbox) || f == feature.Feature(h.inboxView) ||
		f == feature.Feature(h.sessionList) && !h.product.Sessions
}

// releaseVersion is the version the update check compares with AutoDoc's latest release; "" for
// another program, whose releases are its own, so none is looked for.
func (h *Host) releaseVersion() string {
	if h.product != nil {
		return ""
	}
	return h.aboutInfo.Version
}
