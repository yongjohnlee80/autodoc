// Package app is AutoDoc's one binary, with its modes as flags
// (docs/decisions/contract.md#one-binary-modes-as-flags), as a function a main calls
// (docs/decisions/search.md#one-entry-point-for-every-build). --serve is the daemon; --ui is the
// TUI, its client, which starts the daemon when nothing answers:
//
//	autodoc --ui [--dev dir] [workspace]
//
// opens the named workspace, or the one the TUI last used. --call is one verb, as JSON, for a shell
// or an AI agent (AGENTS.md):
//
//	autodoc --call search.query '["kb", "a query", {"limit": 5}]'
//
// --editor is one verb of the page in the AutoDoc that started this agent
// (docs/decisions/crew.md#the-editor-socket). Every verb takes a trailing buffer number, the buffer
// shown without it; editor.buffers lists them
// (docs/decisions/editor.md#buffers-in-lua-and-the-editor-socket):
//
//	autodoc --editor editor.read '[1, 20]'
//	autodoc --editor editor.buffers
//	autodoc --editor editor.read '[1, 20, 3]'   # lines 1 to 20 of buffer 3, shown or not
//	autodoc --editor editor.workspace           # the agent's workspace, the editor's, and the switch since it last asked (docs/decisions/crew.md#workspace-switches-are-told-not-imposed)
//	autodoc --workspace-notice                  # that switch as one line, or nothing: a Claude agent's UserPromptSubmit hook
//
// --contracts prints the verbs' contracts and the error codes, built in this process with no daemon:
//
//	autodoc --contracts [verb | domain.*] [--format json|md]
//
// --check-kbtype validates a KB type's repository, as its CI does, and lists the files it creates:
//
//	autodoc --check-kbtype [dir]
//
// --server is the enterprise search server: headless, it indexes an enterprise's database rows
// through .view files into a schema of the same Postgres (docs/enterprise). Only a build with the
// server tag has it (server_on.go); the others refuse it. --check validates its configuration and
// every view, then exits:
//
//	autodoc --server [--check | --health] server.toml
package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/yongjohnlee80/golib/logger"
	"github.com/yongjohnlee80/golib/search"
	"github.com/yongjohnlee80/golib/search/rank"

	"github.com/yongjohnlee80/autodoc/core/config"
	"github.com/yongjohnlee80/autodoc/core/derived"
	"github.com/yongjohnlee80/autodoc/core/registrations"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/procenv"
)

// Options is what a main hands Main: what makes its build its own.
type Options struct {
	// Version is the build's, stamped in its main package: --version prints it, the daemon reports
	// it, and the TUI compares it with the installed binary's, so it must be real.
	Version string
	// BuildDate is the day the build was made (YYYY-MM-DD), for Help › About; "" shows none.
	BuildDate string
	// Chunkers are the build's own chunkers, by lower-case extension with its dot: a file of one is
	// indexed by it, as kind.Registered (docs/decisions/search.md#registered-chunkers-and-derivers).
	// They are added to golib's code chunkers (.go, .ts, .tsx, .js, .jsx, .mjs, .py, .rs), which every
	// build has. Main refuses one of those extensions, a malformed or built-in one, a derived
	// format's, and a version outside document.indexer's charset. nil: golib's alone, the community
	// build.
	Chunkers map[string]search.Chunker
	// Deriver adds formats beside .docx, .htm and .html, which every build derives
	// (docs/decisions/search.md#derived-document-formats): its formats and their identities are read
	// once, at entry; a file of one is indexed from its derived text, and doc.read serves that text,
	// read-only. A format every build derives is refused. nil: none, the community build.
	Deriver Deriver
	// Rank is the build's search ranking (docs/decisions/search.md#a-builds-own-ranking): its own
	// ranker, the texts the ranker reads, and whether a search answers ranked or not at all. The zero
	// value: the stored ranker models, over the chunks' texts, falling back to recall order.
	Rank Rank
	// guiDrawn, a test's, is told once --gui's window has its first frame, with quit, which ends the
	// UI as a quit does (runGUI). nil: nothing is told, and the window is the backend itself.
	guiDrawn func(quit func())
}

// Rank is a build's search ranking.
type Rank struct {
	// Ranker is the build's own ranker: probed at startup, then the only one in use for the
	// daemon's life, and not persisted; the stored selection is kept, unchangeable, for a build
	// that does not supply one. nil: the stored ranker models.
	Ranker rank.Ranker
	// Window is how many candidates Ranker ranks, 10 to 100; 0: the default (40). It needs Ranker:
	// the stored models' window is the preference ranker.window.
	Window int
	// Texts are the texts the ranker reads for the hits, in any format. nil: each hit's chunk, its
	// breadcrumb then its body.
	Texts rank.TextSource
	// Required answers ranked or not at all: a worded search that asks for the ranker (or runs
	// every stage) and that the ranker cannot rank is refused, never answered in recall order. A
	// search that leaves the ranker out is answered, unranked.
	Required bool
}

// check refuses a Rank a build cannot mean: a window outside the bounds, or one with no ranker.
func (r Rank) check() error {
	switch {
	case r.Window != 0 && r.Ranker == nil:
		return errors.New("Options.Rank.Window needs Options.Rank.Ranker: the stored rankers' window is the preference ranker.window")
	case r.Window != 0 && (r.Window < rank.MinWindow || r.Window > rank.MaxWindow):
		return fmt.Errorf("Options.Rank.Window %d is outside %d to %d", r.Window, rank.MinWindow, rank.MaxWindow)
	}
	return nil
}

// Deriver and Derived are a build's text derivation (core/registrations).
type (
	Deriver = registrations.Deriver
	Derived = registrations.Derived
)

// build is a build as the modes run it: Options validated and frozen once, at entry.
type build struct {
	version   string
	buildDate string
	reg       *registrations.Table
	rank      Rank
	guiDrawn  func(quit func()) // Options.guiDrawn
}

// Main runs autodoc as its CLI does and returns the process's exit code: 2 for usage, 1 for an
// error. It parses args (without the program's name) with its own FlagSet and never calls os.Exit.
func Main(ctx context.Context, args []string, o Options) int {
	return run(ctx, args, o, os.Stdout, os.Stderr)
}

func run(ctx context.Context, args []string, o Options, stdout, stderr io.Writer) int {
	if rest, configPath, ok := sessionCommandArgs(args); ok {
		return sessionMain(ctx, configPath, rest, stdout, stderr)
	}
	if rest, configPath, ok := crewCommandArgs(args); ok { // an agent's `autodoc crew|mail …` (docs/decisions/crew.md#the-agent-guide-and-commands), not a mode
		return crewMainIn(ctx, configFrom(configPath, procenv.Env(nil)), rest, os.Stdin, stdout, stderr)
	}
	chunkers, err := registrations.Builtin(o.Chunkers)
	var reg *registrations.Table
	if err == nil {
		reg, err = registrations.New(chunkers, registrations.Documents(derived.MaxContainer, derived.MaxText), o.Deriver)
	}
	if err == nil {
		err = o.Rank.check()
	}
	if err != nil {
		fmt.Fprintln(stderr, "autodoc:", err)
		return 1
	}
	b := build{version: o.Version, buildDate: o.BuildDate, reg: reg, rank: o.Rank, guiDrawn: o.guiDrawn}
	fs := flag.NewFlagSet("autodoc", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Bool("serve", false, "run the daemon")
	fs.Bool("ui", false, "run the TUI (starts --serve when nothing answers); a workspace name after the flags opens it")
	fs.Bool("gui", false, "run the UI in a window instead of the terminal, as --ui does (a build with the GUI: make build on macOS, or on Linux with its window libraries); a workspace name after the flags opens it")
	dev := fs.String("dev", "", "--ui and --gui: read the TUI's QML from this directory, and follow edits to it")
	var which sessionFlags
	fs.StringVar(&which.name, "session", "", "--ui and --gui: go back to this live session, by its name or its id (autodoc session list), with its agents and terminals")
	fs.BoolVar(&which.fresh, "new", false, "--ui and --gui: start a new session, whose agents and terminals can go on without the window")
	configPath := fs.String("config", "", "config file (default $AUTODOC_CONFIG, else $XDG_CONFIG_HOME/autodoc/config.toml)")
	fs.Bool("version", false, "print the version")
	fs.Bool("contracts", false, `print the daemon's verb contracts and error codes, with no daemon; a verb or "domain.*" after the flags narrows them (AGENTS.md's tables)`)
	fs.Bool("theme-reference", false, "print the installed agent-ready user-theme reference, with no UI or daemon")
	fs.Bool("kb-operations", false, "print the KB operations manual (KB_OPERATIONS.md) this build carries, as a KB's scaffold writes it, with no UI or daemon")
	fs.Bool("tutorial", false, "print the tutorial page whose number is after the flags (autodoc --tutorial 6), or, with none, the list of its pages; in English, with no UI or daemon")
	fs.Bool("check-theme", false, "validate the Theme file after the flags; report every problem, without a UI or daemon")
	fs.Bool("check-kbtype", false, "validate the KB type repository in the directory after the flags (kbtype.toml and tree/, docs/decisions/contract.md#kb-types-are-git-repos-of-files) and list what it creates, without a UI or daemon")
	fs.Bool("new-theme", false, "copy a built-in theme under a new name beside config.toml; never overwrite")
	fs.Bool("keymap-reference", false, "print the reference for keymap.xml, every key's command id with its keys, with no UI or daemon")
	fs.Bool("commands-reference", false, "print the reference for the commands AutoDoc is built with: each one's id, its ':' name and arguments, with no UI or daemon")
	fs.Bool("check-diagram", false, "check the diagrams in the files after the flags (.mmd, .mermaid, .chart.json, .vl.json, or a .md's mermaid and vega-lite fences and the .mmd and .chart.json files it embeds) as --gui draws them, with golib's renderer; print ok or golib's error for each, with no UI or daemon. Exit 0 all drawn, 1 any not drawn, 2 no file, 3 a build without the GUI")
	fs.Bool("diagram-reference", false, "print the Mermaid diagram kinds and the Vega-Lite subset --gui draws, read from golib's renderer, with no UI or daemon. Exit 3 in a build without the GUI")
	fs.Bool("check-keymap", false, "check a keymap.xml (the file after the flags, or the one beside config.toml) as AutoDoc reads it; report every problem, without a UI or daemon")
	fromTheme := fs.String("from", "sepia", "--new-theme: built-in starting theme (default sepia)")
	format := fs.String("format", "json", "--contracts: json or md")
	call := fs.String("call", "", `call a daemon verb and print its result as JSON; its parameters, a JSON array, after the flags (AGENTS.md): --call search.query '["kb", "a query"]'`)
	fs.Bool("workspace-notice", false, "print the line telling this agent the editor's workspace changed since it last asked, or nothing; always exit 0 (a Claude agent's UserPromptSubmit hook, docs/decisions/crew.md#the-workspace-notice-hook)")
	editor := fs.String("editor", "", `call a verb of the page in the AutoDoc that started this agent ($AUTODOC_EDITOR, as $AUTODOC_AGENT) and print its answer as JSON; its parameters, a JSON array, after the flags: --editor editor.read '[1, 20]'`)
	exportFormat := fs.String("export", "", "export a Markdown file as html or text, or a docs folder as a site (its site.toml)")
	exportOutput := fs.String("output", "", "--export: destination file, or a site's folder (required)")
	exportTheme := fs.String("theme", "light", "--export html: light, dark, sepia, retro or mono")
	exportBase := fs.String("base", "", "--export html: the directory relative links are read from, written as file: URLs (default the source's directory)")
	fs.Bool("print-endpoint", false, "print the daemon's endpoint as one line, unix<TAB><socket>: the config's, or the one serving its store")
	fs.Bool("print-daemon", false, "print the daemon serving this config's store as one JSON object, as its hello describes it: {address, store_id, engine, schema, instance, pid, version, protocol, min_protocol}; exit 1 when none answers")
	ensure := fs.Bool("ensure", false, "--print-endpoint and --print-daemon: start the daemon first when nothing answers")
	restart := fs.Bool("restart", false, "--print-endpoint and --print-daemon: stop the daemon serving this store and start this build in its place")
	instance := fs.String("instance", "", "--print-daemon --restart: stop the daemon only while it is this run, its hello's instance; exit 2, with nothing stopped, when another run holds the store")
	serves := fs.Int64("serves", 0, "--print-daemon --restart: stop nothing unless this build serves this protocol; exit 3, with nothing stopped, when it does not")
	session := fs.String("session-host", "", "hold the terminals of the session with this id, for the windows that attach to it: AutoDoc starts it itself")
	sessionScope := fs.String("session-scope", "", "--session-host: the crew scope that the session keeps; without it, and with --session-agents, one that is listed there and free, or a new one")
	sessionAgents := fs.String("session-agents", "", "--session-host: the folder of the agents' folders; with it, the session serves its agents while no window is there")
	standby := fs.Int64("standby", 0, "--serve: for a restart. Exit 3 unless this build serves this protocol; else print ready and wait, serving nothing, until stdin says serve")
	fs.Bool("check-workspaces", false, "report every workspace whose root holds AutoDoc's own config, state or data folder, or lies inside one, as the daemon serving the store lists them; JSON out, exit 1 when one does, 2 when no daemon serves the store")
	fs.Bool("check-store", false, "check the store: SQLite's integrity_check and foreign_key_check, and every sealed secret opened with its key; JSON out, exit 1 on a problem. The daemon serving it checks it when one runs")
	fs.Bool("compact", false, "with the daemon stopped: reclaim unused models' vectors and rewrite the store (VACUUM), after a free-space check")
	copyFrom := fs.String("copy-store-from", "", "copy the SQLite store at this file into the config's empty store on PostgreSQL ([store] engine = \"postgres\", the server build), in one transaction, keeping its ids; with no daemon serving either. Back the file up first: this build's scripts are applied to it")
	fs.Bool("server", false, "run the enterprise search server on the server.toml after the flags (a build with the server tag: make build-server, or a -server release archive; docs/enterprise)")
	check := fs.Bool("check", false, "--server: validate the configuration and every view, confirm each view's order against its source, and exit")
	logLevel := fs.String("log-level", "", "--serve and --server: the least severe record logged, over the config's [log] level: debug, info, notice, warning, error or critical")
	health := fs.Bool("health", false, "--server: ask the running server for its health (GET /v1/health); exit 0 when ok or degraded, 1 otherwise")
	debug := &debugFlag{}
	fs.Var(debug, "debug", "--ui and --gui: record the input and event stream to one JSONL file for an input or IME bug report; =PATH names the file (default autodoc-debug-<date>.jsonl in the working directory). The file contains everything typed, passwords included")
	profile := &profileFlag{}
	fs.Var(profile, "profile", "--ui, --gui and --serve: monitor memory into a directory, =DIR names it (default autodoc-profile-<date>-<mode> in the working directory; AUTODOC_PROFILE=DIR does the same): samples of the Go runtime's memory, a heap profile and the allocation sites holding the most each time the live heap grows, and the profiles on DIR/pprof.sock for --profile-fetch")
	profileFetch := fs.String("profile-fetch", "", "write one profile from a running --profile monitor to DIR/fetched-<profile>-<time>.pb.gz, for go tool pprof: heap, allocs, goroutine or cpu (30 seconds); its DIR after the flags, or AUTODOC_PROFILE's")

	// failed is a mode's error as its exit code: code, after saying why.
	failed := func(err error, code int) int {
		fmt.Fprintln(stderr, "autodoc:", err)
		return code
	}
	modes := []mode{
		{flag: "theme-reference", run: func(string) int { themeReference(stdout); return 0 }},
		{flag: "kb-operations", run: func(string) int {
			if err := kbOperations(stdout, b.version); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
		{flag: "tutorial", arg: true, run: func(page string) int {
			if err := tutorial(stdout, page); err != nil {
				code := 1
				if errors.Is(err, errNoPage) {
					code = 2
				}
				return failed(err, code)
			}
			return 0
		}},
		{flag: "check-theme", arg: true, run: func(file string) int {
			if err := checkTheme(file, stdout); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
		{flag: "new-theme", arg: true, flagsAfter: true, run: func(name string) int {
			if err := newTheme(*configPath, name, *fromTheme, stdout); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
		{flag: "keymap-reference", run: func(string) int { keymapReference(stdout); return 0 }},
		{flag: "commands-reference", run: func(string) int { commandsReference(stdout); return 0 }},
		{flag: "check-kbtype", arg: true, run: func(dir string) int {
			if err := checkKBType(dir, stdout); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
		{flag: "check-diagram", many: true, run: func(string) int { return checkDiagrams(fs.Args(), stdout) }},
		{flag: "diagram-reference", run: func(string) int { return diagramReference(stdout) }},
		{flag: "check-keymap", arg: true, run: func(file string) int {
			if err := checkKeymap(*configPath, file, stdout); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
		{flag: "version", run: func(string) int { fmt.Fprintln(stdout, "autodoc", b.version); return 0 }},
		{flag: "contracts", arg: true, flagsAfter: true, run: func(filter string) int {
			if err := writeContracts(stdout, Contracts(filter), *format); err != nil {
				return failed(err, 2)
			}
			return 0
		}},
		{flag: "check-store", run: func(string) int {
			if err := runCheckStore(ctx, *configPath, stdout); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
		{flag: "check-workspaces", run: func(string) int {
			switch err := runCheckWorkspaces(ctx, *configPath, stdout); {
			case err == nil:
				return 0
			case errors.Is(err, errWorkspacesFlagged):
				return failed(err, 1)
			default:
				return failed(err, 2)
			}
		}},
		{flag: "compact", run: func(string) int {
			if err := runCompact(ctx, *configPath, stdout); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
		{flag: "copy-store-from", asked: func() bool { return *copyFrom != "" }, run: func(string) int {
			if err := runCopyStore(ctx, *configPath, *copyFrom, stdout); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
		{flag: "print-endpoint", oneOf: []string{"ensure", "restart"}, run: func(string) int {
			run := func() error { return runPrintEndpoint(ctx, *configPath, *ensure, stdout) }
			if *restart {
				run = func() error { return runRestart(ctx, *configPath, stdout) }
			}
			if err := run(); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
		{flag: "print-daemon", oneOf: []string{"ensure", "restart"}, run: func(string) int {
			var err error
			switch {
			case *restart && (*instance == "" || *serves == 0):
				err = errors.New("--print-daemon --restart needs --instance and --serves")
			case !*restart && (*instance != "" || *serves != 0):
				err = errors.New("--instance and --serves go with --print-daemon --restart")
			case *restart:
				err = runRestartDaemon(ctx, *configPath, *instance, *serves, stdout)
			default:
				err = runPrintDaemon(ctx, *configPath, *ensure, stdout)
			}
			switch {
			case err == nil:
				return 0
			case errors.Is(err, client.ErrInstanceChanged):
				return failed(err, 2) // another run holds the store: nothing was stopped
			case errors.Is(err, errNotServed):
				return failed(err, 3) // this build does not serve the protocol: nothing was stopped
			}
			return failed(err, 1)
		}},
		{flag: "serve", run: func(string) int {
			level, err := logLevelFlag(*logLevel)
			if err != nil {
				return failed(err, 2)
			}
			ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			if *standby != 0 {
				if err := standBy(ctx, *standby, os.Stdin, stdout); err != nil {
					if errors.Is(err, errNotServed) {
						return failed(err, client.ExitNotServed)
					}
					return failed(err, 1)
				}
				os.Stdout = os.Stderr // stdout was the restart's pipe, whose other end goes with it
			}
			prof, err := startProfile(ctx, profile, "serve", stderr)
			if err != nil {
				return failed(err, 1)
			}
			return serveExit(stderr, runServe(ctx, *configPath, stderr, b, prof.p, level), prof)
		}},
		{flag: "session-host", run: func(string) int {
			ctx, stop := hostSignals(ctx)
			defer stop()
			if err := runSessionHost(ctx, *configPath, *session, *sessionScope, *sessionAgents); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
		{flag: "server", arg: true, flagsAfter: true, oneOf: []string{"check", "health"}, run: func(cfg string) int {
			level, err := logLevelFlag(*logLevel)
			if err != nil {
				return failed(err, 2)
			}
			return serverMode(ctx, cfg, *check, *health, level, stdout, stderr, b.version, failed)
		}},
		{flag: "call", asked: func() bool { return *call != "" }, arg: true, run: func(params string) int {
			ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return callMain(ctx, *configPath, *call, params, stdout, stderr)
		}},
		{flag: "editor", asked: func() bool { return *editor != "" }, arg: true, run: func(params string) int {
			ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return editorMain(ctx, *editor, params, stdout, stderr)
		}},
		{flag: "workspace-notice", run: func(string) int { return workspaceNotice(ctx, os.Getenv, stdout) }},
		{flag: "export", asked: func() bool { return *exportFormat != "" }, arg: true, run: func(src string) int {
			if *exportFormat == "site" {
				theme := "" // site.toml's, unless --theme is given
				fs.Visit(func(f *flag.Flag) {
					if f.Name == "theme" {
						theme = *exportTheme
					}
				})
				if err := siteMain(src, *exportOutput, theme, *exportBase); err != nil {
					return failed(err, 1)
				}
				return 0
			}
			theme := *exportTheme
			if *exportFormat == "html" {
				var err error
				theme, err = exportThemeFor(*configPath, theme)
				if err != nil {
					return failed(err, 1)
				}
			}
			if err := exportMain(src, *exportFormat, *exportOutput, theme, *exportBase); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
		{flag: "ui", arg: true, run: func(ws string) int {
			return uiMode(ctx, *configPath, *dev, ws, which, false, b, stderr, debug, profile)
		}},
		{flag: "gui", arg: true, run: func(ws string) int { return uiMode(ctx, *configPath, *dev, ws, which, true, b, stderr, debug, profile) }},
		{flag: "profile-fetch", asked: func() bool { return *profileFetch != "" }, arg: true, run: func(dir string) int {
			if err := fetchProfile(ctx, *profileFetch, dir, stdout); err != nil {
				return failed(err, 1)
			}
			return 0
		}},
	}
	companions := []companion{
		{flags: []string{"from"}, modes: []string{"new-theme"}},
		{flags: []string{"ensure", "restart"}, modes: []string{"print-endpoint", "print-daemon"}, says: "--ensure and --restart go with --print-endpoint or --print-daemon"},
		{flags: []string{"instance", "serves"}, modes: []string{"print-daemon"}, says: "--instance and --serves go with --print-daemon --restart"},
		{flags: []string{"base", "output", "theme"}, modes: []string{"export"}},
		{flags: []string{"format"}, modes: []string{"contracts"}},
		{flags: []string{"dev"}, modes: []string{"ui", "gui"}},
		{flags: []string{"session", "new"}, modes: []string{"ui", "gui"}},
		{flags: []string{"check", "health"}, modes: []string{"server"}},
		{flags: []string{"debug"}, modes: []string{"ui", "gui"}},
		{flags: []string{"profile"}, modes: []string{"ui", "gui", "serve"}},
		{flags: []string{"standby"}, modes: []string{"serve"}},
		{flags: []string{"session-scope", "session-agents"}, modes: []string{"session-host"}},
		{flags: []string{"log-level"}, modes: []string{"serve", "server"}},
	}
	m, arg, code, ok := choose(fs, args, modes, companions)
	if !ok {
		return code
	}
	*configPath = configFrom(*configPath, procenv.Env(nil))
	return m.run(arg)
}

// EnvConfig names the config file a run reads when no --config names one: an agent's autodoc is
// told its window's this way (on Windows the build itself is on the agent's PATH, with no wrapper to
// pass --config).
const EnvConfig = "AUTODOC_CONFIG"

// configFrom is the config file a run reads: --config's (flag), else $AUTODOC_CONFIG's in env (an
// empty one is none), else "" for the default. A relative one is the working directory's, as a
// relative --config is.
func configFrom(flag string, env procenv.Env) string {
	if flag != "" {
		return flag
	}
	return env.Get(EnvConfig)
}

// uiSignals is ctx until SIGTERM or SIGHUP (the terminal gone): the UI ends and keeps unsaved work
// for the next start. Not SIGINT: the terminal's own keys (ctrl-c among them) are the TUI's.
func uiSignals(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGHUP)
}

// hostSignals ends ctx when a session's process is told to end.
func hostSignals(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
}

// uiMode is --ui and --gui.
func uiMode(ctx context.Context, configPath, dev, ws string, which sessionFlags, gui bool, b build, stderr io.Writer, debug *debugFlag, profile *profileFlag) int {
	ctx, stop := uiSignals(ctx)
	defer stop()
	if err := runUI(ctx, configPath, dev, ws, which, gui, b, debug, profile); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(stderr, "autodoc:", err)
		return 1
	}
	return 0
}

// logLevelFlag is --log-level as the logger's severity, "" when it is not given: the config's
// [log] level then applies.
func logLevelFlag(v string) (logger.Severity, error) {
	if v == "" {
		return "", nil
	}
	s, err := config.ParseLogLevel(v)
	if err != nil {
		return "", fmt.Errorf("--log-level %w", err)
	}
	return s, nil
}
