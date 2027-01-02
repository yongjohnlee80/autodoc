package tui

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/yongjohnlee80/golib/gui/record"
	tuicore "github.com/yongjohnlee80/golib/tui"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
	"github.com/yongjohnlee80/golib/tui/term"

	"github.com/yongjohnlee80/autodoc/core/registrations"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/endpoint"
	"github.com/yongjohnlee80/autodoc/internal/proctree"
	"github.com/yongjohnlee80/autodoc/internal/profiling"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// LaunchOptions is what a program running AutoDoc's TUI changes about how it starts: autodoc's own
// --ui sets the config, the workspace and its version; another client can bring its own daemon,
// layout and About text, and reuse the rest.
type LaunchOptions struct {
	// Product runs the UI as another program than AutoDoc (product.go): ConfigPath, Spawn, Installed
	// and Plugins are then the program's to say, by it. nil is AutoDoc.
	Product *Product
	// ConfigPath is the config file; "" is the default (config.DefaultPath).
	ConfigPath string
	// GUI is set by --gui: the UI is in a window (Options.GUI).
	GUI bool
	// TitleBar is set by a window opened without the system's title bar: AutoDoc draws its own
	// (Options.TitleBar).
	TitleBar bool
	// Dev reads the QML from that directory and follows it as it is edited (Options.Dev).
	Dev string
	// Workspace is the one to open, which the daemon must have; "" is the one last entered.
	Workspace string
	// Session is the id of the session to open (docs/decisions/sessions.md): one that runs is attached
	// to, any other is started. AskSession is a new one, or one that is live, as the user says; FreshSession
	// is a new one of another program's.
	// "" is EnvSessionHost's, if any.
	Session string
	// SessionFrom is a session that is over, whose files the new one opens; SessionAgents starts its
	// agents too.
	SessionFrom   string
	SessionAgents bool
	// SessionInstead is that SessionFrom was to be gone back to, and is over: the user is told.
	SessionInstead bool
	// WorkspaceGone is the workspace that the session was in, when the daemon has it no more: the user is
	// told, in the one that opens.
	WorkspaceGone string
	// FolderGone is the folder that the session of another program was in, when it is there no more: the
	// user is told, and the session keeps it.
	FolderGone string
	// NoSession opens another program's window without a session: its terminals end with it.
	NoSession bool
	// Version is the program's own, for Help › About.
	Version string
	// BuildDate is the day the build was made (YYYY-MM-DD), beside the version in Help › About;
	// "" shows none.
	BuildDate string
	// Spawn starts the daemon when nothing answers on the socket and returns its log's path. nil is
	// client.SpawnServe: this executable's --serve, detached, logging to serve.log in the state directory.
	Spawn func(configPath, stateDir string) (string, error)
	// Installed is the version a restart would start; nil is InstalledVersion (this executable's
	// --version).
	Installed func() (string, error)
	// Layout replaces main.qml (Options.Layout); nil is AutoDoc's.
	Layout []byte
	// About replaces Help › About's text; "" is AutoDoc's, naming the config, the daemon's log and
	// the plugins.
	About string
	// Plugins is where the Plugins menu finds plugins; nil is beside the config, as AutoDoc's.
	Plugins *Plugins
	// TermOptions open the terminal (term.Open).
	TermOptions []term.Option
	// Backend, when set, is the terminal to run on instead of opening one: a test's, say.
	Backend tuicore.Backend
	// Registrations are this binary's own
	// (docs/decisions/search.md#registered-chunkers-and-derivers): the daemon's are compared with
	// them (Options.Registrations). The zero value is the community build's.
	Registrations registrations.Tables
	// ProgramOptions are added to the program's own (Options.ProgramOptions): a build's choice of
	// how the document runs, such as the native style a window build passes. nil: none.
	ProgramOptions []tuidecl.ProgramOption
	// NoteFile is told the note's file that a split of the page shows, as it opens (Options.NoteFile): --gui's Rendered view
	// draws its embeds from it. nil: nothing is told.
	NoteFile func(split, path string)
	// NoteTranslator is told the host's trf (Options.NoteTranslator): --gui's Rendered view
	// composes its notices with it. nil: nothing is told.
	NoteTranslator func(trf func(id string, args ...any) string)
	// Fonts, FontFamilies and DefaultCellFont are the window's fonts (Options.Fonts): --gui's.
	Fonts           FontControl
	FontFamilies    func(mono bool) []string
	DefaultCellFont string
	// Profiler is the window's memory monitor, --profile's, for System › Profiling; nil: none.
	Profiler *profiling.Profiler
	// Chart draws a Vega-Lite spec as inline SVG for a page the browser opens (Options.Chart). nil:
	// the spec stays as it is written.
	Chart func(spec []byte, theme string) (svg string, err error)
	// DebugRecorder, when set, records the TUI's own trace into it as stage "tui"
	// records — the same recording a window build's backend writes its input path
	// into, so one file reads platform → IME → tui in order. A window build also
	// hands it to its backend as the input recorder.
	DebugRecorder record.Recorder
}

// loadPaths is the config at configPath and the paths it names: the one reading of the config
// Launch starts with, and GUIRendererFile reads before a window opens.
func loadPaths(configPath string) (*endpoint.Endpoints, endpoint.Paths, error) {
	e, err := endpoint.Load(configPath)
	if err != nil {
		return nil, endpoint.Paths{}, err
	}
	p, err := e.Paths()
	return e, p, err
}

// guiRendererName is the state directory's mirror of tui.gui.renderer (renderer.go).
const guiRendererName = "gui-renderer"

// GUIRendererFile is where the state directory of the config at configPath mirrors
// tui.gui.renderer, for the GUI build to read as it opens its window, before the store can be read;
// "" when the config cannot be read.
func GUIRendererFile(configPath string) string {
	return stateFile(configPath, guiRendererName)
}

// RendererFile is GUIRendererFile for o: a Product's is in its own state folder.
func (o LaunchOptions) RendererFile() string {
	if o.Product != nil {
		return filepath.Join(o.Product.StateDir, guiRendererName)
	}
	return GUIRendererFile(o.ConfigPath)
}

// TitleBarFile is GUITitleBarFile for o, likewise.
func (o LaunchOptions) TitleBarFile() string {
	if o.Product != nil {
		return filepath.Join(o.Product.StateDir, guiTitleBarName)
	}
	return GUITitleBarFile(o.ConfigPath)
}

// Title is the window's title.
func (o LaunchOptions) Title() string {
	return o.Product.title()
}

// stateFile is the file name in the state directory of the config at configPath; "" when the config
// cannot be read.
func stateFile(configPath, name string) string {
	if _, p, err := loadPaths(configPath); err == nil {
		return filepath.Join(p.StateDir, name)
	}
	return ""
}

// Launch runs AutoDoc's TUI until it quits or ctx ends: it reads the config, attaches to the daemon
// on its socket (starting one when nothing answers), opens the workspace asked for or the one last
// entered, and runs on the terminal.
func Launch(ctx context.Context, o LaunchOptions) error {
	if o.Product != nil {
		return launchProduct(ctx, o)
	}
	e, p, err := loadPaths(o.ConfigPath)
	if err != nil {
		return err
	}
	// the TUI's own state (the last workspace, unsaved work) and a spawned daemon's log live here
	if err := e.MakeStateDir(); err != nil {
		return err
	}
	configPath, stateDir, sock := e.ConfigPath, p.StateDir, p.Socket
	spawn := o.Spawn
	if spawn == nil {
		spawn = client.SpawnServe
	}
	session := NewSession(sock, func() (string, error) { return spawn(configPath, stateDir) }).UseHandoffs(stateDir).ForPaths(p)
	workspace, last := o.Workspace, lastWorkspace(stateDir)
	if workspace != "" {
		if err := checkWorkspace(ctx, session, workspace); err != nil {
			return err
		}
	} else if b, err := os.ReadFile(last); err == nil {
		workspace = strings.TrimSpace(string(b))
	}
	backend, err := o.open()
	if err != nil {
		return err
	}
	// the plugins sit beside the config ($XDG_CONFIG_HOME/autodoc/plugins), their logs in the state
	// directory beside the daemon's
	plugins := Plugins{Dir: filepath.Join(filepath.Dir(configPath), "plugins"), LogDir: filepath.Join(stateDir, "plugins"), Socket: sock}
	if o.Plugins != nil {
		plugins = *o.Plugins
	}
	info := AboutInfo{Version: o.Version, BuildDate: o.BuildDate, Config: configPath,
		Log: filepath.Join(stateDir, "serve.log"), Plugins: plugins.Dir}
	installed := o.Installed
	if installed == nil {
		installed = InstalledVersion
	}
	opts := launchFolders(o.options(backend), filepath.Dir(configPath), stateDir)
	opts.AboutInfo, opts.Workspace, opts.Installed, opts.Plugins, opts.ConfigPath = info, workspace, installed, plugins, configPath
	// a convenience for the next start: nothing depends on it being written
	opts.Remember = func(name string) { _ = os.WriteFile(last, []byte(name+"\n"), 0o600) }
	opts.sessionDir = stateDir
	if opts.work, err = workSessionOf(cmp.Or(o.Session, os.Getenv(EnvSessionHost)), stateDir, configPath, agentBase(opts.AgentDir)); err != nil {
		return err
	}
	none := ""
	if opts.work != nil {
		if err := opts.work.first(ctx); err != nil {
			opts.work, none = nil, err.Error()
		}
	}
	if opts.work != nil {
		opts.work.from = sessionFrom{id: o.SessionFrom, agents: o.SessionAgents, instead: o.SessionInstead}
	}
	host, err := New(session, opts)
	if err != nil {
		return err
	}
	host.workspaceGone, host.sessionNone = o.WorkspaceGone, none
	return host.Run(ctx)
}

// launchProduct is Launch for o.Product. No config of AutoDoc's is read, and the daemon is not
// called before the UI runs: a mismatch, or a workspace the daemon lacks, is said in the UI, where
// a restart can be asked.
func launchProduct(ctx context.Context, o LaunchOptions) error {
	p := o.Product
	if err := p.valid(); err != nil {
		return err
	}
	if err := os.MkdirAll(p.StateDir, 0o700); err != nil {
		return err
	}
	backend, err := o.open()
	if err != nil {
		return err
	}
	opts := o.options(backend)
	opts.Workspace, opts.Installed = o.Workspace, func() (string, error) {
		ctx, cancel := context.WithTimeout(ctx, installedAsk)
		defer cancel()
		return p.installed().version(ctx)
	}
	opts.AboutInfo = AboutInfo{Version: o.Version, BuildDate: o.BuildDate, Config: p.ConfigDir, Plugins: filepath.Join(p.ConfigDir, "plugins")}
	none := ""
	if p.Sessions && o.Session != "" && o.Session != AskSession && o.Session != FreshSession && o.SessionFrom == "" && !sessionhost.Runs(ctx, p.StateDir, o.Session) {
		o.SessionFrom, o.SessionInstead = o.Session, true // over meanwhile: a new one opens with its files
	}
	if o.SessionFrom != "" {
		o.Session = sessionhost.NewID()
	}
	if !o.NoSession {
		if opts.work, err = p.workSession(o.Session); err != nil {
			return err
		}
	}
	if opts.work != nil {
		opts.sessionDir = p.StateDir
		opts.work.from = sessionFrom{id: o.SessionFrom, instead: o.SessionInstead}
		if err := opts.work.first(ctx); err != nil {
			opts.work, none = nil, err.Error()
		}
	}
	host, err := New(productSession(p), productOptions(opts, p))
	if err != nil {
		return err
	}
	host.folderGone, host.sessionNone = o.FolderGone, none
	return host.Run(ctx)
}

// open is the backend to run on: the one given, else the terminal.
func (o LaunchOptions) open() (tuicore.Backend, error) {
	if o.Backend != nil {
		return o.Backend, nil
	}
	b, err := term.Open(o.TermOptions...)
	if err != nil {
		return nil, fmt.Errorf("cannot open the terminal: %w", err)
	}
	return b, nil
}

// options are the host's that o gives as they are, on backend, whichever program runs.
func (o LaunchOptions) options(backend tuicore.Backend) Options {
	appOpts := []tuicore.AppOption{tuicore.WithBackend(backend)}
	if o.DebugRecorder != nil {
		appOpts = append(appOpts, tuicore.WithTrace(feature.TraceTo(o.DebugRecorder)))
	}
	return Options{
		Backend:         backend,
		GUI:             o.GUI,
		About:           o.About,
		App:             appOpts,
		Dev:             o.Dev,
		Layout:          o.Layout,
		Profiler:        o.Profiler,
		Registrations:   o.Registrations,
		TitleBar:        o.TitleBar,
		ProgramOptions:  o.ProgramOptions,
		NoteFile:        o.NoteFile,
		NoteTranslator:  o.NoteTranslator,
		Fonts:           o.Fonts,
		FontFamilies:    o.FontFamilies,
		DefaultCellFont: o.DefaultCellFont,
		Chart:           o.Chart,
	}
}

// checkWorkspace connects (starting the daemon when nothing answers) and refuses a workspace the
// daemon does not have, naming the ones it has.
func checkWorkspace(ctx context.Context, session *Session, name string) error {
	if err := session.Connect(ctx); err != nil {
		return err
	}
	res, err := session.Call(ctx, "workspace.list")
	if err != nil {
		return fmt.Errorf("listing the workspaces: %w", err)
	}
	var names []string
	for _, w := range res.([]any) {
		m, _ := w.(map[string]any)
		n, _ := m["name"].(string)
		if n == name {
			return nil
		}
		names = append(names, n)
	}
	if len(names) == 0 {
		return fmt.Errorf("no workspace named %q: there are none yet; run autodoc --ui and add one (Go › Manage workspaces…)", name)
	}
	return fmt.Errorf("no workspace named %q; the workspaces are: %s", name, strings.Join(names, ", "))
}

// InstalledVersion is the version of the program a restart starts: the binary at this one's path,
// asked afresh, since an update replaces it while the TUI runs.
func InstalledVersion() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return versionOf(exe)
}

// versionOf is what the autodoc at exe says its version is.
func versionOf(exe string) (string, error) {
	out, err := proctree.NoWindow(exec.Command(exe, "--version")).Output()
	if err != nil {
		return "", err
	}
	return versionSaid(out)
}

// versionSaid reads what --version printed.
func versionSaid(out []byte) (string, error) {
	v, ok := strings.CutPrefix(strings.TrimSpace(string(out)), "autodoc ")
	if !ok {
		return "", fmt.Errorf("autodoc --version said %q", out)
	}
	return v, nil
}
