package tui

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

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
	// Features follow the host's own, made once the host can lend a Core.
	Features func(feature.Core) []feature.Feature
	// SignColumn shows the column of signs left of the page's text, for a program whose features set them
	// (feature.GutterMark).
	SignColumn bool
	// Translations holds the program's own text, one <Name>_<language>.xml for each language, as
	// AutoDoc's qml/i18n holds its. It is read once. nil is a program with none.
	Translations fs.FS

	// env is what the installed autodoc runs in, for the cells; nil is this process's
	env []string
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

// launchFolders are the folders and files the host is given: configDir holds what the user writes,
// stateDir what the UI keeps.
func launchFolders(o Options, configDir, stateDir string) Options {
	o.AgentDir = filepath.Join(stateDir, "agent")
	o.RecoveryDir = filepath.Join(stateDir, "recovery")
	o.CrashDir = filepath.Join(stateDir, "crash")
	o.EditorDir = filepath.Join(stateDir, "editor")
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

// installed is the autodoc p runs on.
func (p *Product) installed() installedAutodoc {
	return installedAutodoc{bin: p.Autodoc, config: p.AutodocConfig, env: p.env}
}

// productSession is p's session: its own name, held to this build's protocol, its daemon named by
// the installed autodoc.
func productSession(p *Product) *Session {
	return NewSession("", nil).As(p.Name).NoOlder().UseFinder(p.installed().daemon)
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

// notAProducts is whether f is a feature another program's window leaves out: the agents, their crew
// and their sessions, whose scopes and mail are AutoDoc's windows'.
func (h *Host) notAProducts(f feature.Feature) bool {
	return f == feature.Feature(h.agents) || f == feature.Feature(h.crew) || f == feature.Feature(h.crewInbox) || f == feature.Feature(h.inboxView) ||
		f == feature.Feature(h.sessionList)
}

// releaseVersion is the version the update check compares with AutoDoc's latest release; "" for
// another program, whose releases are its own, so none is looked for.
func (h *Host) releaseVersion() string {
	if h.product != nil {
		return ""
	}
	return h.aboutInfo.Version
}
