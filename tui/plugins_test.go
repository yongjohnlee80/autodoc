package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"maps"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tuicore "github.com/yongjohnlee80/golib/tui"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
	"github.com/yongjohnlee80/golib/tui/style"

	"github.com/yongjohnlee80/autodoc/internal/proctree"
	"github.com/yongjohnlee80/autodoc/plugin"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE PLUGINS (docs/decisions/plugins.md#plugins-are-separate-programs) — the Plugins menu lists
// the plugins folder; a plugin's dialog shows its frames and takes its keys; Esc, a crash, silence
// or another protocol close it, and the close leaves nothing of the plugin running.
//
// The plugin is this test binary, run again: TestMain serves as one when its first argument is
// testPluginArg (the manifest's command).

const testPluginArg = "autodoc-test-plugin"

// setupRecorderEnv, set to a folder, makes this test binary a stand-in for an agent's own autodoc
// asked its crew setup: it writes its arguments (one a line), its environment and its working
// folder there (args, env, pwd) and answers a setup, or, with setupAnswerEnv "other", something
// that is none (crewguide_test.go).
const (
	setupRecorderEnv = "AUTODOC_TUI_SETUP_RECORDER"
	setupAnswerEnv   = "AUTODOC_TUI_SETUP_ANSWER"
)

// recordSetup is that stand-in.
func recordSetup(dir string) int {
	wd, _ := os.Getwd()
	for name, text := range map[string]string{"args": strings.Join(os.Args[1:], "\n") + "\n",
		"env": strings.Join(os.Environ(), "\n") + "\n", "pwd": wd + "\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if os.Getenv(setupAnswerEnv) == "other" {
		fmt.Println("something else")
		return 0
	}
	fmt.Println(`{"argv":[],"env":{},"mail_via":"mcp"}`)
	return 0
}

func TestMain(m *testing.M) {
	if dir := os.Getenv(setupRecorderEnv); dir != "" {
		os.Exit(recordSetup(dir))
	}
	if dir := os.Getenv(installedStandInEnv); dir != "" {
		os.Exit(standInAutodoc(dir)) // an installed autodoc, as its folder scripts it (installed_test.go)
	}
	if os.Getenv(argvPrinterEnv) == "1" {
		_ = json.NewEncoder(os.Stdout).Encode(os.Args[1:])
		os.Exit(0)
	}
	if len(os.Args) >= 3 && os.Args[1] == testPluginArg {
		os.Exit(runTestPlugin(os.Args[2]))
	}
	if os.Getenv(heldGitEnv) != "" {
		os.Exit(heldGitMain()) // git, as heldGit's clone that waits (heldgit_test.go)
	}
	if os.Getenv(bridgeCellEnv) != "" {
		bridgeCell() // a stand-in crew helper (crewbridges_test.go): it waits to be signalled
	}
	// No test reaches the registry, nor reads the user's cache of it, unless it serves its own
	// (servedRegistry): opening the add dialog fetches it.
	cache, err := os.MkdirTemp("", "autodoc-registry-")
	if err != nil {
		panic(err)
	}
	// The package's own defaults, set once before any test runs: each test tunes its own from them
	// (seams_test.go).
	defaultSeams.registry = registrySource{url: "http://127.0.0.1:1/index.json", cacheDir: func() (string, error) { return cache, nil }}
	defaultSeams.offerAgentSetup = false  // the setup cells turn it on (agentsetup_test.go)
	defaultSeams.offerVimQuestion = false // the Vim question's cells turn it on (vimquestion_test.go)
	watchConsoleEvents()                  // on Windows, a console event that ends the run says so
	code := m.Run()
	_ = os.RemoveAll(cache)
	os.Exit(code)
}

// runTestPlugin is the test plugin, in one of its modes.
func runTestPlugin(mode string) int {
	switch mode {
	case "true": // a build step that succeeds, on every OS (no true program on Windows)
		return 0
	case "step": // an install build, as sh -c would run it, on every OS (teststep_test.go)
		if len(os.Args) < 4 {
			fmt.Fprintln(os.Stderr, "step: no script")
			return 2
		}
		return testStep(os.Args[3])
	case "silent": // never answers: asleep, never a bare select{}, which a process with no other
		// goroutine ends as a deadlock (exit status 2), as Windows' test binary is
		for {
			time.Sleep(time.Hour)
		}
	case "otherprotocol": // answers in a protocol its manifest does not say
		conn := testStdio()
		done := make(chan struct{})
		var link *plugin.Link
		linked := make(chan struct{}) // plugin.open can arrive before NewLink returns link: see rawcalls
		link, _ = plugin.NewLink(context.Background(), conn, func(m string, _ []any) {
			<-linked
			if m == plugin.MethodOpen {
				_ = link.Notify(context.Background(), plugin.MethodReady, plugin.ReadyParams(plugin.Protocol+1))
			}
			if m == plugin.MethodClose {
				close(done)
			}
		})
		close(linked)
		<-done
		return 0
	case "gc": // collects garbage all the time, drawing a count: the SDK's pipes must survive it
		e := &echo{mode: mode}
		go func() {
			for i := 0; ; i++ {
				runtime.GC()
				e.mu.Lock()
				if e.peer != nil {
					f := plugin.NewFrame(e.w, e.h)
					f.Text(0, 0, fmt.Sprintf("tick %d", i), plugin.Style{})
					_ = e.peer.Frame(f)
				}
				e.mu.Unlock()
				time.Sleep(20 * time.Millisecond)
			}
		}()
		if err := plugin.Serve(context.Background(), e); err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			return 1
		}
		return 0
	case "rawcalls": // protocol 3's host.call as a plugin that is not the SDK sends it: numbers its own
		conn := testStdio()
		done := make(chan struct{})
		ctx := context.Background()
		var link *plugin.Link
		// The host sends plugin.open as it starts the plugin, so the link's goroutine can pass it on
		// before NewLink has returned link: the handler waits for it, or it sees nil, panics (which
		// the link recovers, ending itself), and never answers ready.
		linked := make(chan struct{})
		call := func(n int64, id string, args ...string) {
			_ = link.Notify(ctx, plugin.MethodCall, plugin.CallParams(plugin.Call{Num: n, ID: id, Args: args}))
		}
		link, _ = plugin.NewLink(ctx, conn, func(m string, p []any) {
			<-linked
			switch m {
			case plugin.MethodOpen:
				o, _ := plugin.ReadOpen(p)
				_ = link.Notify(ctx, plugin.MethodReady, plugin.ReadyParams(o.Protocol))
			case plugin.MethodCommand:
				switch id, _ := plugin.ReadCommand(p); id {
				case "dup": // a call with no number; 7 again while 7 waits, then 8; 9 malformed
					_ = link.Notify(ctx, plugin.MethodCall, []any{map[string]any{"id": "lua.mark"}})
					call(7, "lua.mark", "a")
					call(7, "lua.mark", "b")
					call(8, "lua.mark", "c")
					_ = link.Notify(ctx, plugin.MethodCall, []any{map[string]any{"call": 9, "id": "lua.mark", "args": []any{1}}})
				case "busy":
					for i := range 70 {
						call(int64(i+1), "lua.mark")
					}
				case "once":
					call(1, "lua.mark", "p")
				case "redraw": // view.redraw, as the Jupyter plugin runs it once it keeps a cell's outputs
					call(1, "view.redraw")
				case "newbuf": // buffer.new: a draft named q.sql (buffernew_test.go)
					call(1, "buffer.new", "q.sql", "SELECT 1;\n")
				case "callwith": // protocol 7's args: a call numbered args[0], to args[1], with the rest
					if args := plugin.ReadCommandArgs(p); len(args) >= 2 {
						n, _ := strconv.ParseInt(args[0], 10, 64)
						call(n, args[1], args[2:]...)
					}
				case "ping":
					fmt.Fprintln(os.Stderr, "said: pong")
				case "session": // protocol 7's slot, as a plugin that is not the SDK sends it
					_ = link.Notify(ctx, plugin.MethodSession, []any{map[string]any{"values": map[string]any{"token": "tok-raw"}}})
				case "bigsession": // a slot over its keys' bound, past the SDK's own check
					values := map[string]any{"token": "tok-big"}
					for i := range plugin.MaxSessionKeys {
						values[fmt.Sprint("k", i)] = "v"
					}
					_ = link.Notify(ctx, plugin.MethodSession, []any{map[string]any{"values": values}})
				case "badsession": // a value that is not a string
					_ = link.Notify(ctx, plugin.MethodSession, []any{map[string]any{"values": map[string]any{"token": 7}}})
				case "notifywith": // protocol 8: args are the id ("" for none), ongoing ("1"), then the message
					if args := plugin.ReadCommandArgs(p); len(args) >= 3 {
						n := map[string]any{"message": strings.Join(args[2:], " ")}
						if args[0] != "" {
							n["id"] = args[0]
						}
						if args[1] == "1" {
							n["ongoing"] = true
						}
						_ = link.Notify(ctx, plugin.MethodNotify, []any{n})
					}
				case "menuwith": // protocol 11: args are the row's id, its title ("" for none), enabled ("1", "0", "" for none)
					if args := plugin.ReadCommandArgs(p); len(args) >= 3 {
						m := map[string]any{"id": args[0]}
						if args[1] != "" {
							m["title"] = args[1]
						}
						if args[2] != "" {
							m["enabled"] = args[2] == "1"
						}
						_ = link.Notify(ctx, plugin.MethodMenu, []any{m})
					}
				case "badnotify": // a message that is not a string; an ongoing notice with no id
					_ = link.Notify(ctx, plugin.MethodNotify, []any{map[string]any{"message": 7}})
					_ = link.Notify(ctx, plugin.MethodNotify, []any{map[string]any{"message": "no id", "ongoing": true}})
				case "manynotify": // one ongoing id past MaxActiveNotices
					for i := range plugin.MaxActiveNotices + 1 {
						_ = link.Notify(ctx, plugin.MethodNotify, []any{map[string]any{"message": fmt.Sprint("task ", i), "id": fmt.Sprint("t", i), "ongoing": true}})
					}
				}
			case plugin.MethodResult:
				res, _ := plugin.ReadResult(p)
				fmt.Fprintf(os.Stderr, "said: result %d %v %s\n", res.Num, res.OK, res.Error)
			case plugin.MethodClose:
				close(done)
			}
		})
		close(linked)
		<-done
		return 0
	case "table", "tablestall", "tablereuse", "table1000", "kinds", "kindsbad": // protocol 4 and 5: a table of rows, paged (plugintable_test.go, resultspanel_test.go)
		return runTablePlugin(mode)
	case "session": // protocol 7: the slot, the close's reason and a command's arguments (pluginsession_test.go)
		if err := plugin.Serve(context.Background(), sessioned{&echo{mode: mode}}); err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			return 1
		}
		return 0
	case "allkeys": // protocol 13: a card with every key (pluginkeys_linux_test.go)
		if err := plugin.Serve(context.Background(), keyed{&echo{mode: mode}}); err != nil {
			fmt.Fprintln(os.Stderr, "serve:", err)
			return 1
		}
		return 0
	case "deaf": // ignores plugin.close and SIGTERM, starting nothing: only the kill ends it
		signal.Ignore(syscall.SIGTERM)
	case "stubborn": // ignores plugin.close and SIGTERM, and starts a child of its own
		signal.Ignore(syscall.SIGTERM)
		startTestChild()
	}
	e := &echo{mode: mode}
	if err := plugin.Serve(context.Background(), e); err != nil {
		fmt.Fprintln(os.Stderr, "serve:", err)
		return 1
	}
	return 0
}

// startTestChild starts the test binary as a silent plugin, a child that sleeps until it is ended,
// on every OS, and writes its pid to the plugin's log as "child <pid>".
func startTestChild() {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "child:", err)
		return
	}
	child := exec.Command(exe, testPluginArg, "silent")
	if err := child.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "child:", err)
		return
	}
	fmt.Fprintf(os.Stderr, "child %d\n", child.Process.Pid)
}

// testStdio is the plugin's stdin and stdout as plugin.Serve makes them: pollable descriptors on
// Unix, the process's own handles on Windows (testStdioFiles).
func testStdio() net.Conn {
	in, out := testStdioFiles()
	return plugin.FileConn(in, out)
}

// echo draws what it has been sent: its size and theme, and the keys, one row each; q asks the host
// to close it (host.close), but in mode "typist", where q is a letter typed. In mode "snap"
// (protocol 4) a command says the document it runs on, and the key w holds it until the test lets
// it go (plugintable_test.go).
type echo struct {
	mode  string
	mu    sync.Mutex
	peer  *plugin.Peer
	w, h  int
	lines []string
	doc   plugin.Document
}

func (e *echo) Open(p *plugin.Peer, o plugin.Open) {
	e.peer, e.w, e.h = p, o.Width, o.Height
	e.say(fmt.Sprintf("open %dx%d %s %s p%d", o.Width, o.Height, o.Theme.Name, o.Theme.Colors["document.cursor"], o.Protocol))
	if e.mode == "stubborn" {
		fmt.Fprintln(os.Stderr, "stubborn: opened")
	}
	if e.mode == "leaver" { // starts a child; a key then ends it of itself, leaving the child running
		startTestChild()
	}
}

func (e *echo) Key(k plugin.Key) {
	if e.mode == "leaver" { // exits of itself, its child left running
		os.Exit(0)
	}
	if e.mode == "snap" && k.Key == "w" {
		e.hold()
		return
	}
	if e.mode == "caller" && k.Key == "k" { // a call from a Key handler, on Serve's own queue
		ok, err := e.peer.Call("lua.mark", "key")
		e.say(fmt.Sprintf("called key %v %v", ok, err))
		return
	}
	switch k.Key {
	case "q":
		if e.mode == "typist" { // a plugin typing into a field of its own: q is a letter
			break
		}
		_ = e.peer.Close()
	case "x":
		fmt.Fprintln(os.Stderr, "boom: the test plugin crashed")
		os.Exit(3)
	case "t":
		_ = e.peer.Title("Titled")
	case "c":
		f := plugin.NewFrame(e.w, e.h)
		f.Text(0, 0, "RED", plugin.Style{FG: "red", BG: "#0000ff", Bold: true})
		f.Text(4, 0, "odd", plugin.Style{FG: "bleu"})
		_ = e.peer.Frame(f)
		return
	}
	e.say(fmt.Sprintf("key %s ctrl=%v", k.Key, k.Ctrl))
}

func (e *echo) Resize(w, h int) {
	e.w, e.h = w, h
	e.say(fmt.Sprintf("resize %dx%d", w, h))
}

func (e *echo) Theme(t plugin.Theme) { e.say("theme " + t.Name) }

// protocol 2's: a card's focus, a command, the feed's document
func (e *echo) Focus(focused bool) { e.say(fmt.Sprintf("focus %v", focused)) }

// fromThePlugin is what the echo plugin writes into the clipboard with each surface.
const fromThePlugin = "from the plugin"

// Surface is protocol 10's: the echo plugin draws one frame into its surface, reports a caret,
// writes the clipboard, asks for a pointer shape, and says each frame's outcome.
func (e *echo) Surface(sf *plugin.Surface, info plugin.SurfaceInfo) {
	e.say(fmt.Sprintf("surface gen %d %.0fx%.0f", info.Gen, info.W, info.H))
	_ = e.peer.SetCaret(plugin.Caret{X: 1, Y: 2, W: 2, H: 12, Baseline: 10})
	_ = e.peer.WriteClipboard(fromThePlugin)
	_ = e.peer.SetPointerShape("hand")
	_ = e.peer.SetPointerShape("hand")
	go func() {
		b, err := sf.Buffer(context.Background())
		if err != nil {
			return
		}
		for i := range b.Pix {
			b.Pix[i] = 0xff
		}
		if _, err := sf.Present(b, image.Rectangle{}, 1); err != nil {
			e.say("present: " + err.Error())
			return
		}
		d := <-sf.Done()
		e.say("frame.done " + d.Outcome)
	}()
}

func (e *echo) SurfacePointer(p plugin.SurfacePointer) {
	e.say(fmt.Sprintf("spointer %s %s", p.Kind, p.Button))
}

func (e *echo) Paste(text string) { e.say("paste " + text) }

func (e *echo) Pointer(p plugin.Pointer) {
	e.say(fmt.Sprintf("pointer %s %s %d,%d x%d", p.Kind, p.Button, p.X, p.Y, p.Count))
}
func (e *echo) Command(id string) {
	if e.mode == "snap" {
		e.say(snapLine(id, e.doc))
		return
	}
	if target, ok := callerTargets[id]; ok && e.mode == "caller" { // a call from a Command handler
		ok, err := e.peer.Call(target, "1")
		e.say(fmt.Sprintf("called %s %v %v", id, ok, err))
		return
	}
	e.say("command " + id)
}

// callerTargets are the ids the caller plugin's commands call.
var callerTargets = map[string]string{"mark": "lua.mark", "boom": "lua.boom", "undeclared": "file.save",
	"unknown": "lua.nope", "plugin": "plugin.caller.mark"}

func (e *echo) Document(d plugin.Document) {
	e.doc = d
	if e.mode == "snap" { // its notes can be near the link's limit: their size, not their text
		e.say(fmt.Sprintf("doc v%d %d bytes large=%v", d.Version, len(d.Text), d.TooLarge))
		return
	}
	sel := ""
	for _, r := range d.Selection {
		sel += fmt.Sprintf(" sel %d:%d-%d:%d", r.Start.Line, r.Start.Col, r.End.Line, r.End.Col)
	}
	e.say(fmt.Sprintf("doc %q v%d %q at %d:%d%s large=%v", d.Path, d.Version, d.Text, d.Cursor.Line, d.Cursor.Col, sel, d.TooLarge))
}
func (e *echo) Hide() { e.say("hide") }
func (e *echo) Show() { e.say("show") }

func (e *echo) Close() {
	fmt.Fprintln(os.Stderr, "echo: closing")
	if e.mode == "stubborn" {
		select {} // never returns: the host must stop it
	}
	for e.mode == "deaf" {
		time.Sleep(time.Hour) // never returns either, asleep (silent's note)
	}
}

func (e *echo) say(line string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	fmt.Fprintln(os.Stderr, "said: "+line) // a service has no surface: its log is where a test reads it
	e.lines = append(e.lines, line)
	f := plugin.NewFrame(e.w, e.h)
	for i, l := range e.lines[max(0, len(e.lines)-e.h):] {
		f.Text(0, i, l, plugin.Style{})
	}
	_ = e.peer.Frame(f)
}

// keyed is echo at protocol 13 (mode "allkeys"): it says each key with its kind, each pointer event with where
// it was, and a paste with the chord that asked for it. A press of f shows its cells, one of p its pixels, and one of w writes
// the clipboard.
type keyed struct{ *echo }

func (k keyed) Key(e plugin.Key) {
	mods := ""
	for _, m := range []struct {
		on   bool
		name string
	}{{e.Ctrl, "C"}, {e.Alt, "A"}, {e.Shift, "S"}, {e.Super, "W"}} {
		if m.on {
			mods += m.name + "-"
		}
	}
	k.say(strings.TrimSpace(fmt.Sprintf("k %s%s %s", mods, e.Key, e.Kind)))
	if e.Kind != "release" && e.Key == "w" {
		_ = k.peer.WriteClipboard(fmt.Sprint("written ", len(k.lines)))
		k.say("wrote")
	}
	if e.Kind != "release" && (e.Key == "f" || e.Key == "p") {
		if err := k.peer.SurfaceShown(e.Key == "p"); err != nil {
			k.say("shown: " + err.Error())
		}
	}
}

func (k keyed) PasteKey(text string, chord plugin.Key) {
	k.say(fmt.Sprintf("k paste %q with %s %s ctrl=%v", text, chord.Key, chord.Kind, chord.Ctrl))
}

func (k keyed) Surface(sf *plugin.Surface, info plugin.SurfaceInfo) {
	k.say(fmt.Sprintf("releases %v", info.Releases))
	k.echo.Surface(sf, info)
}

func (k keyed) SurfacePointer(p plugin.SurfacePointer) {
	k.say(fmt.Sprintf("p %s %s %.0f,%.0f", p.Kind, p.Button, p.X, p.Y))
}

// sessioned is echo at protocol 7 (mode "session"). It says the slot it was opened with, a command's
// arguments, and the reason it is closed. Its slot's values are said reversed: a test looks for a
// value itself in the logs and the notices, where the host must never write one.
//
//	login <v>   the slot set to {token = v}
//	big         a slot over the bounds, which the SDK refuses before sending it
//	flood       the slot set again and again, until the link is gone
type sessioned struct{ *echo }

func (s sessioned) Open(p *plugin.Peer, o plugin.Open) {
	s.echo.Open(p, o)
	s.say("session " + slotLine(o.Session))
}

func (s sessioned) CommandArgs(id string, args []string) {
	switch id {
	case "login":
		v := "tok-1"
		if len(args) > 0 {
			v = args[0]
		}
		s.say(fmt.Sprintf("login %s %v", reverse(v), s.peer.SetSession(map[string]string{"token": v})))
	case "big":
		err := s.peer.SetSession(map[string]string{"token": strings.Repeat("x", plugin.MaxSessionValue+1)})
		s.say(fmt.Sprintf("big %v", errors.Is(err, plugin.ErrSessionBounds)))
	case "flood":
		go func() {
			for i := 0; ; i++ {
				if s.peer.SetSession(map[string]string{"token": fmt.Sprint("tok-flood-", i)}) != nil {
					return
				}
			}
		}()
	default:
		s.say(fmt.Sprintf("args %s %q", id, args))
	}
}

// Close says why it is closed: straight to the log, as a frame may no longer be read.
func (s sessioned) Close() { fmt.Fprintln(os.Stderr, "said: reason "+s.peer.CloseReason()) }

// slotLine is a slot as sessioned says it: its keys in order, each value reversed; "none" for none.
func slotLine(values map[string]string) string {
	if values == nil {
		return "none"
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(values)) {
		out = append(out, k+"="+reverse(values[k]))
	}
	return "{" + strings.Join(out, ",") + "}"
}

func reverse(s string) string {
	r := []rune(s)
	slices.Reverse(r)
	return string(r)
}

// ---------------------------------------------------------------- the host's side

// installTestPlugin writes a plugin.toml for the test plugin in mode, in dir/<name>.
func installTestPlugin(t *testing.T, dir, name, mode string, w, h int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	toml := fmt.Sprintf("name = %q\ntitle = %q\nkind = \"dialog\"\nprotocol = 1\ncommand = [%q, %q, %q]\n[dialog]\nwidth = %d\nheight = %d\n",
		name, strings.ToUpper(name[:1])+name[1:], exe, testPluginArg, mode, w, h)
	if err := os.WriteFile(filepath.Join(p, "plugin.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
}

// installPlugin2 writes a protocol-2 manifest for the test plugin in mode: kind, then extra, the
// rest of the manifest (its tables).
// pluginStartWait bounds what waits on a plugin's start: its process started (this test binary,
// on a loaded Windows runner a fresh one that is scanned as it starts) and its first answer, not a
// frame's change, which decltest's WaitTimeout bounds. The clock only turns a start that never comes
// into a failure rather than a hang.
var pluginStartWait = 10 * time.Second * raceFactor

func installPlugin2(t *testing.T, dir, name, kind, mode, extra string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	toml := fmt.Sprintf("name = %q\ntitle = %q\nkind = %q\nprotocol = 2\ncommand = [%q, %q, %q]\n%s",
		name, strings.ToUpper(name[:1])+name[1:], kind, exe, testPluginArg, mode, extra)
	if err := os.WriteFile(filepath.Join(p, "plugin.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
}

// installPlugin3 writes a protocol-3 manifest for the test plugin in mode: kind, then extra.
func installPlugin3(t *testing.T, dir, name, kind, mode, extra string) {
	t.Helper()
	installPlugin2(t, dir, name, kind, mode, extra)
	path := filepath.Join(dir, name, "plugin.toml")
	b, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), "protocol = 2\n", "protocol = 3\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// installPlugin7 writes a protocol-7 manifest for the test plugin in mode: kind, then extra.
func installPlugin7(t *testing.T, dir, name, kind, mode, extra string) {
	t.Helper()
	installPluginAt(t, dir, name, kind, mode, extra, 7)
}

// installPluginAt writes a manifest of protocol p for the test plugin in mode: kind, then extra.
func installPluginAt(t *testing.T, dir, name, kind, mode, extra string, p int) {
	t.Helper()
	installPlugin2(t, dir, name, kind, mode, extra)
	path := filepath.Join(dir, name, "plugin.toml")
	b, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), "protocol = 2\n", fmt.Sprintf("protocol = %d\n", p), 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// shorten sets the plugin deadlines for a test's programs, before they start.
func shorten(t *testing.T, handshake, grace, term time.Duration) {
	s := tune(t)
	s.pluginHandshake, s.pluginGrace, s.pluginTermGrace = handshake, grace, term
}

// pluginTUI runs the TUI with the plugins in dir, and stops what it started when the test ends.
func pluginTUI(t *testing.T, dir string) (*running, string) {
	t.Helper()
	return pluginTUIWith(t, dir, nil)
}

// pluginTUIWith is pluginTUI with these preferences stored before the TUI starts.
func pluginTUIWith(t *testing.T, dir string, prefs map[string]string) (*running, string) {
	t.Helper()
	return pluginLuaTUI(t, dir, prefs, "")
}

// pluginLuaTUI is pluginTUIWith, with the user's Lua commands in luaDir.
func pluginLuaTUI(t *testing.T, dir string, prefs map[string]string, luaDir string) (*running, string) {
	t.Helper()
	all := maps.Clone(testPrefs)
	maps.Copy(all, prefs)
	d := startDaemonWith(t, "", map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{prefs: all})
	return pluginTUIOn(t, d, dir, luaDir)
}

// pluginTUIOn is a TUI on d with the plugins in dir: another attached to the same store, as after a
// restart.
func pluginTUIOn(t *testing.T, d *daemon, dir, luaDir string) (*running, string) {
	t.Helper()
	logs := t.TempDir()
	r := runTUI(t, NewSession(d.sock, nil), Options{Plugins: Plugins{Dir: dir, LogDir: logs, Socket: d.sock}, LuaDir: luaDir})
	r.connected(t)
	stopPluginRunsAtTheEnd(t, r)
	return r, logs
}

// stopPluginRunsAtTheEnd shuts down, at the test's end, every plugin run r's program still has
// (running, or stopped and still closing), and waits for each: a run's process works in its
// plugin's folder, which Windows won't remove while it does, so the folder's TempDir cleanup, run
// after this one, can. Linux would let the folder go and the process run on, unseen.
// A cell that quit its program has no loop to read on: its runs are read there and then, the loop's
// state this goroutine's once the program has stopped (Quit closes after Run returns).
func stopPluginRunsAtTheEnd(t *testing.T, r *running) {
	t.Helper()
	t.Cleanup(func() {
		collect := func() []*pluginRun {
			var out []*pluginRun
			for _, p := range r.h.plugins.running {
				out = append(out, p)
			}
			for p := range r.h.plugins.stopping { // stopped, still closing: its folder is in use until it exits
				out = append(out, p)
			}
			return out
		}
		got := make(chan []*pluginRun, 1)
		r.h.p.Post(func() { got <- collect() })
		var runs []*pluginRun
		select {
		case runs = <-got:
		case <-r.s.Quit(): // the program has stopped: nothing posted runs now
			runs = collect()
		case <-time.After(decltest.WaitTimeout): // a loop held: the cell's failure, not a hang of the run
			t.Errorf("the program's loop never answered within %s: its plugin runs were not shut down", decltest.WaitTimeout)
			return
		}
		for _, p := range runs {
			p.shutdown()
		}
	})
}

func (r *running) openPlugin(key string) *pluginRun {
	return onLoop(r, func() *pluginRun { r.h.plugins.openPlugin(key); return r.h.plugins.running[key] })
}

// waitShown waits for text on the screen, longer than a screen's usual wait: a plugin is a process
// to start, and under -race this test binary, which is the plugin, is slow to.
func (r *running) waitShown(t *testing.T, text string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !strings.Contains(r.s.String(), text) {
		if time.Now().After(deadline) {
			t.Fatalf("%q never appeared:\n%s", text, r.s)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitNotice waits for a notification saying text: the history keeps it whole, where a toast wraps
// and goes.
func (r *running) waitNotice(t *testing.T, text string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !onLoop(r, func() bool {
		for _, n := range r.h.noticeLog.Items {
			if strings.Contains(n.Text, text) {
				return true
			}
		}
		return false
	}) {
		if time.Now().After(deadline) {
			t.Fatalf("no notification %q; the history: %v", text, onLoop(r, func() []feature.Notice { return r.h.noticeLog.Items }))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func pidAlive(pid int) bool { return proctree.Alive(pid) }

// TestThePluginsMenuListsThePluginsFolder: each plugin is an entry, one that cannot run is listed
// disabled with why, and a directory with no plugin.toml, or a clone being added, is not listed.
func TestThePluginsMenuListsThePluginsFolder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installTestPlugin(t, dir, "echo", "echo", 30, 6)
	for name, toml := range map[string]string{
		"broken":   "name = \n",
		"future":   fmt.Sprintf("name = \"future\"\nkind = \"dialog\"\nprotocol = %d\ncommand = [\"x\"]\n", plugin.Protocol+1),
		"panel":    "name = \"panel\"\nkind = \"panel\"\nprotocol = 1\ncommand = [\"x\"]\n",
		"nocmd":    "name = \"nocmd\"\nkind = \"dialog\"\nprotocol = 1\n",
		"Upper":    "name = \"Upper\"\nkind = \"dialog\"\nprotocol = 1\ncommand = [\"x\"]\n",
		"z-echo2":  "name = \"echo\"\nkind = \"dialog\"\nprotocol = 1\ncommand = [\"x\"]\n",
		"sideways": "name = \"sideways\"\nkind = \"dialog\"\nprotocol = 1\ncommand = [\"x\"]\n[dialog]\nplacements = [\"middle\"]\n",
		"escaper":  "name = \"escaper\"\nkind = \"dialog\"\nprotocol = 1\ncommand = [\"x\"]\n[dialog]\nesc = \"quit\"\n",
		"huge":     "name = \"huge\"\nkind = \"dialog\"\nprotocol = 1\ncommand = [\"x\"]\n[dialog]\nheight = \"150%\"\n",
	} {
		_ = os.MkdirAll(filepath.Join(dir, name), 0o755)
		_ = os.WriteFile(filepath.Join(dir, name, "plugin.toml"), []byte(toml), 0o644)
	}
	_ = os.MkdirAll(filepath.Join(dir, "not-a-plugin"), 0o755)
	r, _ := pluginTUI(t, dir)
	r.keys(t, decltest.Alt('p'))
	r.s.WaitForText(t, "Echo")
	sc := r.s.String()
	for _, want := range []string{"broken — plugin.toml:", "future — " + fmt.Sprintf("protocol %d; this AutoDoc speaks 1 to %d", plugin.Protocol+1, plugin.Protocol),
		`panel — kind "panel": want dialog or service`, "nocmd — no command",
		`Upper — name "Upper": want lower-case`, `echo — the name "echo" is echo's already`,
		`sideways — placement "middle": want center, top`, `escaper — esc "quit": want close or hide`,
		`huge — plugin.toml:`} {
		if !strings.Contains(sc, want) {
			t.Errorf("the menu lacks %q:\n%s", want, sc)
		}
	}
	if strings.Contains(sc, "not-a-plugin") {
		t.Errorf("a directory with no plugin.toml is listed:\n%s", sc)
	}
	rows := onLoop(r, func() int { return len(r.h.plugins.pluginList) })
	if rows != 10 {
		t.Errorf("%d plugins listed, want 10", rows)
	}
	r.keys(t, esc())

	// with none, the menu is its Add and Manage entries
	none, _ := pluginTUI(t, t.TempDir())
	none.keys(t, decltest.Alt('p'))
	none.s.WaitForText(t, "Manage plugins…")
	if !strings.Contains(none.s.String(), "no plugins yet") {
		t.Errorf("an empty folder's menu:\n%s", none.s)
	}
	if n := onLoop(none, func() int { return len(none.h.plugins.pluginList) }); n != 0 {
		t.Errorf("%d plugins in an empty folder", n)
	}
}

// TestAPluginsDialogShowsItsFramesAndTakesItsKeys: the menu starts the plugin; the dialog, titled,
// shows what it draws, told the size and the theme; keys reach it in order, Esc does not; a
// frame's colours are the theme vocabulary; a title it sets shows; Esc closes it and stops it.
func TestAPluginsDialogShowsItsFramesAndTakesItsKeys(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installTestPlugin(t, dir, "echo", "echo", 30, 6)
	r, logs := pluginTUI(t, dir)
	r.keys(t, decltest.Alt('p'))
	r.s.WaitForText(t, "Echo")
	r.keys(t, enter())
	r.waitShown(t, "open 30x6 dark #ffaf00 p1") // the size, dark's cursor from its values, and the manifest's protocol
	if !strings.Contains(r.s.String(), "Echo · Esc closes") {
		t.Fatalf("the dialog is not titled:\n%s", r.s)
	}
	r.keys(t, key('a'), decltest.Ctrl('b'), tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: tuicore.KeyUp})
	r.s.WaitForText(t, "key Up ctrl=false")
	sc := r.s.String()
	if !strings.Contains(sc, "key a ctrl=false") || !strings.Contains(sc, "key b ctrl=true") ||
		strings.Index(sc, "key a") > strings.Index(sc, "key b") {
		t.Fatalf("the keys, in order:\n%s", sc)
	}
	r.keys(t, key('t'))
	r.s.WaitForText(t, "Titled · Esc closes")

	r.keys(t, key('c'))
	r.s.WaitForText(t, "RED odd")
	run := onLoop(r, func() *pluginRun { return r.h.plugins.running["echo"] })
	cells := onLoop(r, func() []pluginCell { run.mu.Lock(); defer run.mu.Unlock(); return run.frame[0] })
	if fg, _ := cells[0].st.GetForeground(); fg != style.ANSI(1) {
		t.Errorf("RED's colour = %v, want ANSI red", fg)
	}
	if bg, _ := cells[0].st.GetBackground(); bg != style.RGB(0, 0, 0xff) {
		t.Errorf("RED's background = %v, want #0000ff", bg)
	}
	pid := run.cmd.Process.Pid

	r.keys(t, esc())
	r.s.WaitFor(t, "the dialog closed", func(sc string) bool { return !strings.Contains(sc, "Esc closes") })
	select {
	case <-run.exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the plugin did not exit after Esc")
	}
	if pidAlive(pid) {
		t.Errorf("the plugin %d is still running", pid)
	}
	log, _ := os.ReadFile(filepath.Join(logs, "echo.log"))
	if !strings.Contains(string(log), "echo: closing") || !strings.Contains(string(log), "1 unknown colours") {
		t.Errorf("the plugin's log:\n%s", log)
	}
	if n := onLoop(r, func() int { return len(r.h.plugins.running) }); n != 0 {
		t.Errorf("%d plugins still open", n)
	}
}

// TestAPluginThatFailsClosesItsDialogAndSaysWhy: a crash, silence, another protocol, a command that
// is not there, each closes the dialog with a toast naming the cause.
func TestAPluginThatFailsClosesItsDialogAndSaysWhy(t *testing.T) {
	t.Parallel()
	// the plugins that answer get a handshake longer than a loaded runner's start of this test binary
	// (the plugin) under -race; only the one that never answers is held to the short deadline
	shorten(t, 30*time.Second, 2*time.Second, time.Second)
	dir := t.TempDir()
	installTestPlugin(t, dir, "crash", "echo", 30, 6)
	installTestPlugin(t, dir, "silent", "silent", 30, 6)
	installTestPlugin(t, dir, "future", "otherprotocol", 30, 6)
	_ = os.MkdirAll(filepath.Join(dir, "gone"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "gone", "plugin.toml"),
		[]byte("name = \"gone\"\nkind = \"dialog\"\nprotocol = 1\ncommand = [\"./no-such-program\"]\n"), 0o644)
	r, _ := pluginTUI(t, dir)

	r.openPlugin("crash")
	r.waitShown(t, "open 30x6")
	r.keys(t, key('x'))
	r.waitNotice(t, "crash exited (exit status 3): boom: the test plugin crashed")

	onLoop(r, func() bool { r.h.seams.pluginHandshake = 4 * time.Second; return true }) // read as a plugin opens, on the loop
	r.openPlugin("silent")
	r.waitNotice(t, "silent did not answer in 4s")
	onLoop(r, func() bool { r.h.seams.pluginHandshake = 30 * time.Second; return true })

	r.openPlugin("future")
	r.waitNotice(t, fmt.Sprintf("future speaks protocol %d; its manifest says 1", plugin.Protocol+1))

	if r.openPlugin("gone") != nil {
		t.Error("a plugin that did not start is open")
	}
	r.waitNotice(t, "gone did not start")
	if n := onLoop(r, func() int { return len(r.h.plugins.running) }); n != 0 {
		t.Errorf("%d plugins still open after failing", n)
	}
}

// TestTheCloseStopsAStubbornPluginAndWhatItStarted: a plugin that ignores plugin.close and SIGTERM
// is killed after the deadlines, with the child it started, while it is busy — nothing of it runs.
func TestTheCloseStopsAStubbornPluginAndWhatItStarted(t *testing.T) {
	t.Parallel()
	shorten(t, 5*time.Second, 200*time.Millisecond, 200*time.Millisecond)
	dir := t.TempDir()
	installTestPlugin(t, dir, "stubborn", "stubborn", 30, 6)
	r, logs := pluginTUI(t, dir)
	run := r.openPlugin("stubborn")
	r.waitShown(t, "open 30x6")
	child := waitTestChild(t, logs, "stubborn")
	pid := run.cmd.Process.Pid
	r.keys(t, esc())
	select {
	case <-run.shutDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the close did not end")
	}
	// Unix: SIGKILL to its group. Windows: the job terminated with code 1, Stop and kill alike.
	var ee *exec.ExitError
	if !errors.As(run.exitErr, &ee) {
		t.Errorf("the plugin ended with %v, want it ended by the stop", run.exitErr)
	} else if runtime.GOOS == "windows" && ee.ExitCode() != 1 {
		t.Errorf("the plugin ended with %v, want exit status 1 (its job terminated)", run.exitErr)
	} else if runtime.GOOS != "windows" && ee.ProcessState.String() != "signal: killed" {
		t.Errorf("the plugin ended with %v, want killed", run.exitErr)
	}
	for _, p := range []int{pid, child} {
		if !waitGone(p, 2*time.Second) {
			t.Errorf("process %d is still running", p)
		}
	}
}

// TestAPluginThatExitsLeavesItsChildAsEachOSHoldsIt: a plugin that starts a child, then exits of
// itself at a key (once the child is seen running), is closed. On Windows the close of its job ends the child it left; on Unix its group was
// never signalled, so the child lives on (the stated difference between the two).
func TestAPluginThatExitsLeavesItsChildAsEachOSHoldsIt(t *testing.T) {
	t.Parallel()
	shorten(t, 5*time.Second, 200*time.Millisecond, 200*time.Millisecond)
	dir := t.TempDir()
	installTestPlugin(t, dir, "leaver", "leaver", 30, 6)
	r, logs := pluginTUI(t, dir)
	run := r.openPlugin("leaver")
	if run == nil {
		t.Fatal("the plugin did not start")
	}
	r.waitShown(t, "open 30x6")
	child := waitTestChild(t, logs, "leaver")
	r.keys(t, key('e')) // the plugin exits of itself
	select {
	case <-run.shutDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the plugin's exit did not close it")
	}
	if run.exitErr != nil {
		t.Errorf("the plugin ended with %v, want it to exit of itself", run.exitErr)
	}
	if runtime.GOOS == "windows" {
		if !waitGone(child, 2*time.Second) {
			t.Errorf("the child %d the plugin left is still running after its job closed", child)
		}
		return
	}
	time.Sleep(200 * time.Millisecond) // a group stop, were one sent, has landed by now
	if !pidAlive(child) || zombie(child) {
		t.Errorf("the child %d the plugin left was ended; on Unix it lives on", child)
	}
}

// waitTestChild is the pid of the child the plugin name started (startTestChild), read from its log
// in logs once it is there and running. The test's end kills it if it still runs: a cell that fails
// because the child outlived the stop leaves no sleeper behind.
func waitTestChild(t *testing.T, logs, name string) int {
	t.Helper()
	var child int
	deadline := time.Now().Add(5 * time.Second)
	for child == 0 && time.Now().Before(deadline) {
		b, _ := os.ReadFile(filepath.Join(logs, name+".log"))
		if i := strings.Index(string(b), "child "); i >= 0 {
			fmt.Sscanf(string(b[i:]), "child %d", &child)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if child == 0 || !pidAlive(child) {
		t.Fatalf("the plugin's child is not running (%d)", child)
	}
	t.Cleanup(func() {
		if p, err := os.FindProcess(child); err == nil && pidAlive(child) {
			_ = p.Kill()
		}
	})
	return child
}

// waitGone says p ended within d: no longer running, or a zombie its parent has yet to reap (whose
// reaping is init's once its parent is gone).
func waitGone(p int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if !pidAlive(p) || zombie(p) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// zombie says p has exited and waits for its parent to reap it: gone, for this test.
func zombie(p int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", p))
	if err != nil {
		return false
	}
	f := strings.Fields(string(b))
	return len(f) > 2 && f[2] == "Z"
}

// appendManifest adds lines to a test plugin's manifest's [dialog] table, which it ends with.
func appendManifest(t *testing.T, dir, name, lines string) {
	t.Helper()
	path := filepath.Join(dir, name, "plugin.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, []byte(lines)...), 0o644); err != nil {
		t.Fatal(err)
	}
}

// dialogEdges are the columns of the dialog titled title: its left and right corners, -1 when it
// is not on the screen.
func (r *running) dialogEdges(title string) (left, right int) {
	for _, row := range strings.Split(r.s.String(), "\n") {
		if i := strings.Index(row, "╭ "+title); i >= 0 {
			rs := []rune(row)
			l := len([]rune(row[:i]))
			for j := l; j < len(rs); j++ {
				if rs[j] == '╮' {
					return l, j
				}
			}
		}
	}
	return -1, -1
}

// TestADialogSitsWhereItsManifestSaysAndTheUserMovesIt: a plugin designed for the right and the
// left opens on the right, its first; Place moves it to the left at once and keeps the choice in the
// store; with no placements it is centred.
func TestADialogSitsWhereItsManifestSaysAndTheUserMovesIt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installTestPlugin(t, dir, "echo", "echo", 30, 6)
	installTestPlugin(t, dir, "side", "echo", 30, 6)
	appendManifest(t, dir, "side", "placements = [\"right\", \"left\"]\n")
	logs := t.TempDir()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	r := runTUI(t, NewSession(d.sock, nil), Options{Plugins: Plugins{Dir: dir, LogDir: logs, Socket: d.sock}})
	r.connected(t)
	stopPluginRunsAtTheEnd(t, r)

	r.openPlugin("side")
	r.waitShown(t, "╭ Side")
	if _, right := r.dialogEdges("Side"); right != 99 {
		t.Fatalf("a right-first dialog ends at column %d, want 99 (the edge):\n%s", right, r.s)
	}
	r.h.p.Post(r.h.plugins.managePlugins)
	r.s.WaitFor(t, "the manager listed", func(string) bool { return onLoop(r, func() int { return len(r.h.plugins.managedPlugins.All()) }) == 2 })
	i := onLoop(r, func() int {
		for i, m := range r.h.plugins.managedPlugins.All() {
			if m.e.m.Name == "side" {
				return i
			}
		}
		return -1
	})
	r.h.p.Post(func() { r.h.plugins.placePlugin(i) })
	r.waitWithin(t, "the choice stored", daemonWait, func() bool {
		m, err := d.db.Preferences(context.Background())
		return err == nil && m["tui.plugin.side.placement"] == "left"
	})
	r.h.p.Post(func() { r.h.closeDialog("pluginManager") })
	r.s.WaitFor(t, "moved to the left", func(string) bool { l, _ := r.dialogEdges("Side"); return l == 0 })

	r.keys(t, esc())
	r.s.WaitFor(t, "side closed", func(string) bool { return onLoop(r, func() bool { return r.h.plugins.running["side"] == nil }) })
	r.openPlugin("echo")
	r.waitShown(t, "╭ Echo")
	if left, right := r.dialogEdges("Echo"); left < 30 || right > 69 {
		t.Fatalf("an unplaced dialog spans %d–%d, want centred:\n%s", left, right, r.s)
	}
}

// TestAStoredPlacementIsReadAtStart: the placement kept in the store is the dialog's from the
// start; one the manifest does not offer is ignored, and the first it offers is used.
func TestAStoredPlacementIsReadAtStart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installTestPlugin(t, dir, "side", "echo", 30, 6)
	appendManifest(t, dir, "side", "placements = [\"right\", \"left\"]\n")
	installTestPlugin(t, dir, "odd", "echo", 30, 6)
	appendManifest(t, dir, "odd", "placements = [\"right\", \"left\"]\n")
	d := startDaemonWith(t, "", map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{prefs: map[string]string{
		"tui.status.shown": "true", "tui.plugin.side.placement": "left", "tui.plugin.odd.placement": "bottom"}})
	r := runTUI(t, NewSession(d.sock, nil), Options{Plugins: Plugins{Dir: dir, LogDir: t.TempDir(), Socket: d.sock}})
	r.s.WaitFor(t, "the stored placement read", func(string) bool {
		return onLoop(r, func() bool { return r.h.prefs.pluginPlace["side"] == "left" })
	})
	stopPluginRunsAtTheEnd(t, r)
	r.openPlugin("side")
	r.waitShown(t, "╭ Side")
	if l, _ := r.dialogEdges("Side"); l != 0 {
		t.Fatalf("the stored left placement: the dialog starts at column %d:\n%s", l, r.s)
	}
	r.keys(t, esc())
	r.s.WaitFor(t, "side closed", func(string) bool { return onLoop(r, func() bool { return r.h.plugins.running["side"] == nil }) })
	r.openPlugin("odd")
	r.waitShown(t, "╭ Odd")
	if _, rt := r.dialogEdges("Odd"); rt != 99 {
		t.Fatalf("a stored placement the manifest does not offer is used (ends at %d):\n%s", rt, r.s)
	}
}

// TestEscHidesAPluginWithItsOwnQuit: esc = "hide" hides the dialog and tells the plugin, which
// runs on; its menu entry shows it again and tells it so; its own close ends it.
func TestEscHidesAPluginWithItsOwnQuit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installTestPlugin(t, dir, "game", "echo", 30, 6)
	appendManifest(t, dir, "game", "esc = \"hide\"\n")
	r, _ := pluginTUI(t, dir)
	run := r.openPlugin("game")
	r.waitShown(t, "Game · Esc hides")
	r.waitShown(t, "open 30x6")
	r.keys(t, esc())
	r.s.WaitFor(t, "hidden", func(sc string) bool { return !strings.Contains(sc, "Esc hides") })
	select {
	case <-run.exited:
		t.Fatal("Esc ended a plugin that hides")
	case <-time.After(300 * time.Millisecond):
	}
	if onLoop(r, func() *pluginRun { return r.h.plugins.running["game"] }) != run {
		t.Fatal("the hidden plugin is not kept")
	}
	r.openPlugin("game")
	r.waitShown(t, "show") // the plugin was told it was hidden, then shown
	if !strings.Contains(r.s.String(), "hide") {
		t.Fatalf("the plugin was not told it was hidden:\n%s", r.s)
	}
	r.keys(t, key('q')) // its own quit: host.close
	select {
	case <-run.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("its own quit did not end it")
	}
}

// TestAHeightInPercentIsTheScreensShare: height = "80%" lays the dialog out at 80% of the rows it
// may use, and the plugin is opened at that size.
func TestAHeightInPercentIsTheScreensShare(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installTestPlugin(t, dir, "tall", "echo", 30, 6)
	b, _ := os.ReadFile(filepath.Join(dir, "tall", "plugin.toml"))
	_ = os.WriteFile(filepath.Join(dir, "tall", "plugin.toml"), []byte(strings.Replace(string(b), "height = 6", "height = \"80%\"", 1)), 0o644)
	r, _ := pluginTUI(t, dir) // 30 rows
	r.openPlugin("tall")
	r.waitShown(t, "open 30x")
	h := onLoop(r, func() int { return r.h.plugins.running["tall"].view.laidH })
	if h < 20 || h > 24 {
		t.Fatalf("an 80%% dialog is %d rows inside its border on a 30-row screen", h)
	}
	if !strings.Contains(r.s.String(), fmt.Sprintf("open 30x%d", h)) {
		t.Fatalf("the plugin was opened at another size than laid (%d):\n%s", h, r.s)
	}
}

// TestAPluginOutlivesGarbageCollection: a plugin that collects garbage keeps its pipes. The SDK
// once re-opened fd 1 and left the original os.Stdout unreferenced, so its finalizer closed the
// pipe at the next GC and the plugin ended some seconds in, cleanly and without a word.
func TestAPluginOutlivesGarbageCollection(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installTestPlugin(t, dir, "gc", "gc", 30, 6)
	r, _ := pluginTUI(t, dir)
	run := r.openPlugin("gc")
	// its count past 60, dozens of collections in. It draws a new count every 20 ms, faster than a
	// loaded screen draws, so a frame showing exactly "tick 60" may never be drawn: the count is read
	ticks := regexp.MustCompile(`tick (\d+)`)
	r.waitWithin(t, "a count of 60 or more", 20*time.Second, func() bool {
		m := ticks.FindStringSubmatch(r.s.String())
		n := -1
		if m != nil {
			n, _ = strconv.Atoi(m[1])
		}
		return n >= 60
	})
	select {
	case <-run.exited:
		t.Fatalf("the plugin exited under garbage collection: %v", run.exitErr)
	default:
	}
}

// TestAPluginIsToldTheThemeAndTheSizeItGot: a theme switch reaches the open plugin, and a dialog
// larger than the screen is laid out smaller, and the plugin is opened at that size.
func TestAPluginIsToldTheThemeAndTheSizeItGot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installTestPlugin(t, dir, "echo", "echo", 200, 60)
	r, _ := pluginTUI(t, dir) // 100×30
	r.openPlugin("echo")
	r.waitShown(t, "open ")
	w, h := onLoop(r, func() int { return r.h.plugins.running["echo"].view.laidW }), onLoop(r, func() int { return r.h.plugins.running["echo"].view.laidH })
	// plugin.open waits for the first layout: the plugin is opened at the size it got, not asked
	if w >= 200 || h >= 60 || !strings.Contains(r.s.String(), fmt.Sprintf("open %dx%d", w, h)) {
		t.Fatalf("laid %dx%d; the screen:\n%s", w, h, r.s)
	}
	r.h.p.Post(func() { r.h.switchTheme("retro") })
	r.waitShown(t, "theme retro") // a whole layout's reload, then the plugin's own frame: no frame's clock
}

// ---------------------------------------------------------------- adding and managing

// pluginRepo is a git repository holding the test plugin: its plugin.toml, whose build writes
// built.txt, and whose command is this test binary in echo mode.
func pluginRepo(t *testing.T, title, build string) string {
	t.Helper()
	repo := t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	commitPlugin(t, repo, title, build)
	return repo
}

// commitPlugin commits the test plugin's manifest into repo.
func commitPlugin(t *testing.T, repo, title, build string) {
	t.Helper()
	commitPluginNamed(t, repo, "echo", title, build)
}

// commitPluginNamed commits the test plugin's manifest, as the plugin name, into repo.
func commitPluginNamed(t *testing.T, repo, name, title, build string) {
	t.Helper()
	commitPluginAs(t, repo, name, "echo", title, build)
}

// commitPluginAs commits the test plugin's manifest, as the plugin name in mode, into repo.
func commitPluginAs(t *testing.T, repo, name, mode, title, build string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// the build runs through the test binary's step mode, as sh -c would run it: on every OS
	toml := fmt.Sprintf("name = %q\ntitle = %q\nkind = \"dialog\"\nprotocol = 1\ncommand = [%q, %q, %q]\n[dialog]\nwidth = 30\nheight = 6\n[install]\nbuild = [%q, %q, \"step\", %q]\n",
		name, title, exe, testPluginArg, mode, exe, testPluginArg, build)
	if err := os.WriteFile(filepath.Join(repo, "plugin.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "plugin.toml")
	runGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", title)
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// question waits for PluginConfirm, and is what it asks.
func (r *running) question(t *testing.T) string {
	t.Helper()
	read := func() string {
		return onLoop(r, func() string {
			if r.h.plugins.pendingPlugin == nil {
				return ""
			}
			v, _ := r.h.p.Tree().Source("App.pluginQuestion")
			return v.Raw
		})
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if q := read(); q != "" && strings.Contains(r.s.String(), "Yes, at my own risk") {
			return q
		}
		if time.Now().After(deadline) {
			t.Fatalf("PluginConfirm never opened; %s; the history: %v\nthe screen:\n%s", onLoop(r, r.cardsState),
				onLoop(r, func() []feature.Notice { return r.h.noticeLog.Items }), r.s.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// cardsState is where the cards stand, for a failure's message: the candidate on PluginConfirm, the
// one whose card is up, the yes-or-no question, and every live candidate's state (opState). Read on
// the loop, which owns them.
func (r *running) cardsState() string {
	name := func(c *candidate) string {
		if c == nil {
			return "none"
		}
		return c.key()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "on PluginConfirm: %s, its question set: %v; the card up: %s; a question asked: %v %q",
		name(r.h.plugins.pendingPlugin), r.h.plugins.pendingPlugin != nil && func() bool {
			v, _ := r.h.p.Tree().Source("App.pluginQuestion")
			return v.Raw != ""
		}(), name(r.h.cands.onCard), r.h.asker.Pending, r.h.asker.Current.Title)
	for _, k := range slices.Sorted(maps.Keys(r.h.cands.ops)) {
		fmt.Fprintf(&b, "; %s: state %d", k, r.h.cands.ops[k].state)
	}
	return b.String()
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	ds, _ := os.ReadDir(dir)
	var out []string
	for _, d := range ds {
		out = append(out, d.Name())
	}
	return out
}

// TestAddingAPluginFromAGitURLAsksFirst: the clone runs nothing; the question names the source, the
// commit, the build and the command, with the warning; No throws the clone away; Yes builds it, puts
// it in the folder and in the Plugins menu, and it runs.
func TestAddingAPluginFromAGitURLAsksFirst(t *testing.T) {
	t.Parallel()
	repo := pluginRepo(t, "Echo", "echo built > built.txt")
	commit := runGit(t, repo, "rev-parse", "--short", "HEAD")
	dir := t.TempDir()
	r, _ := pluginTUI(t, dir)
	url := "file://" + repo

	r.keys(t, decltest.Alt('p'))
	r.s.WaitForText(t, "Add from a git URL…")
	r.keys(t, key('a'))
	r.s.WaitForText(t, "the plugin's git repository")
	r.keys(t, decltest.Type(url)...)
	r.keys(t, enter())
	q := r.question(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Echo (echo)", "from  " + url, "at    " + commit,
		"Its build runs:  " + exe + " " + testPluginArg + " step echo built > built.txt", "It then starts:  ", "at your own risk"} {
		if !strings.Contains(q, want) {
			t.Errorf("the question lacks %q:\n%s", want, q)
		}
	}
	if got := entries(t, dir); len(got) != 1 || !strings.HasPrefix(got[0], stagePrefix) {
		t.Fatalf("before the answer the folder holds %v, want one staged clone", got)
	}
	if _, err := os.Stat(filepath.Join(dir, entries(t, dir)[0], "built.txt")); err == nil {
		t.Fatal("the build ran before the question was answered")
	}
	if n := onLoop(r, func() int { return len(r.h.plugins.pluginList) }); n != 0 {
		t.Fatalf("a staged clone is listed as a plugin (%d)", n)
	}

	r.keys(t, key('n'))
	r.waitNotice(t, "echo not added")
	// the candidate's end removes its stage on a worker, after the notice: wait for it
	r.s.WaitFor(t, "No's stage removed", func(string) bool { return len(entries(t, dir)) == 0 })

	r.h.p.Post(func() { r.h.plugins.addPlugin(url) })
	r.question(t)
	r.keys(t, key('y'))
	r.waitNotice(t, "added echo at "+commit+": Plugins › Echo")
	if b, err := os.ReadFile(filepath.Join(dir, "echo", "built.txt")); err != nil || string(b) != "built\n" {
		t.Fatalf("the build did not run in the plugin's directory: %q, %v", b, err)
	}
	r.openPlugin("echo")
	r.waitShown(t, "open 30x6")
}

// TestWhatIsNotAPluginIsNotAdded: a URL git cannot clone, a repository with no plugin.toml, one that
// cannot run, one already installed and a build that fails are each refused, saying why, and leave
// nothing in the folder.
func TestWhatIsNotAPluginIsNotAdded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r, logs := pluginTUI(t, dir)
	add := func(url string) { r.h.p.Post(func() { r.h.plugins.addPlugin(url) }) }

	add("file:///no/such/repository")
	r.waitNotice(t, "not added: git clone:")

	empty := t.TempDir()
	runGit(t, empty, "init", "-q")
	_ = os.WriteFile(filepath.Join(empty, "README"), []byte("x"), 0o644)
	runGit(t, empty, "add", "README")
	runGit(t, empty, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "x")
	add("file://" + empty)
	r.waitNotice(t, "not added: the repository has no plugin.toml at its top")

	future := t.TempDir()
	runGit(t, future, "init", "-q")
	_ = os.WriteFile(filepath.Join(future, "plugin.toml"), []byte(fmt.Sprintf("name = \"future\"\nkind = \"dialog\"\nprotocol = %d\ncommand = [\"x\"]\n", plugin.Protocol+1)), 0o644)
	runGit(t, future, "add", "plugin.toml")
	runGit(t, future, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "x")
	add("file://" + future)
	r.waitNotice(t, "not added: "+fmt.Sprintf("protocol %d; this AutoDoc speaks 1 to %d", plugin.Protocol+1, plugin.Protocol))

	failing := pluginRepo(t, "Echo", "echo nope >&2; exit 4")
	add("file://" + failing)
	r.question(t)
	r.keys(t, key('y'))
	r.waitNotice(t, "echo not installed: its build failed (exit status 4): nope")
	// the candidate's end removes its stage on a worker, after the notice: wait for it
	r.s.WaitFor(t, "the refused plugin's stage removed", func(string) bool { return len(entries(t, dir)) == 0 })
	if log, _ := os.ReadFile(filepath.Join(logs, "echo-install.log")); !strings.Contains(string(log), "nope") {
		t.Errorf("the install log: %q", log)
	}

	installTestPlugin(t, dir, "echo", "echo", 30, 6)
	add("file://" + pluginRepo(t, "Echo", "true"))
	r.waitNotice(t, "not added: echo is installed already: Manage plugins… updates it")
}

// TestAPluginIsUpdatedAndRemovedFromTheManager: the manager lists the plugin with its source and
// commit; Update… fetches, asks about the new commit's build, and moves to it; it says when there is
// nothing new; Remove… asks, then takes the directory away and the menu entry with it.
func TestAPluginIsUpdatedAndRemovedFromTheManager(t *testing.T) {
	t.Parallel()
	repo := pluginRepo(t, "Echo", "echo one > built.txt")
	dir := t.TempDir()
	installTestPlugin(t, dir, "local", "echo", 30, 6)
	r, _ := pluginTUI(t, dir)
	r.h.p.Post(func() { r.h.plugins.addPlugin("file://" + repo) })
	r.question(t)
	r.keys(t, key('y'))
	r.waitNotice(t, "added echo at")

	r.h.p.Post(r.h.plugins.managePlugins)
	r.s.WaitForText(t, "local: put in the folder by hand")
	r.s.WaitFor(t, "the clone's source listed", func(string) bool { // the column elides it on screen
		return onLoop(r, func() bool {
			for _, m := range r.h.plugins.managedPlugins.All() {
				if m.e.m.Name == "echo" && m.source == "file://"+repo && m.commit != "" {
					return true
				}
			}
			return false
		})
	})

	before := onLoop(r, func() []managedPlugin { return slices.Clone(r.h.plugins.managedPlugins.All()) })

	commitPlugin(t, repo, "Echo two", "echo two > built.txt")
	next := runGit(t, repo, "rev-parse", "--short", "HEAD")
	i := onLoop(r, func() int {
		for i, m := range r.h.plugins.managedPlugins.All() {
			if m.e.m.Name == "echo" {
				return i
			}
		}
		return -1
	})
	r.h.p.Post(func() { r.h.plugins.startUpdatePlugin(i) })
	if q := r.question(t); !strings.Contains(q, "at    "+next) || !strings.Contains(q, "echo two > built.txt") {
		t.Fatalf("the update's question is not the new commit's:\n%s", q)
	}
	r.keys(t, key('y'))
	r.waitNotice(t, "updated echo at "+next)
	if b, _ := os.ReadFile(filepath.Join(dir, "echo", "built.txt")); string(b) != "two\n" {
		t.Errorf("the update's build: %q", b)
	}
	r.s.WaitFor(t, "the new title listed", func(string) bool {
		return onLoop(r, func() bool {
			for _, e := range r.h.plugins.pluginList {
				if e.m.Title == "Echo two" {
					return true
				}
			}
			return false
		})
	})
	// Update again while the row still shows the commit before the update, as it does until the
	// manager's listing, run off the loop, comes back: up to date all the same.
	r.h.p.Post(func() { r.h.plugins.managedPlugins.Reset(before); r.h.plugins.startUpdatePlugin(i) })
	r.waitNotice(t, "echo is up to date at "+next)

	r.h.p.Post(func() { r.h.plugins.startRemovePlugin(i) })
	r.s.WaitForText(t, "remove the plugin?")
	r.keys(t, key('y'))
	r.waitNotice(t, "removed echo")
	if _, err := os.Stat(filepath.Join(dir, "echo")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the plugin's directory is still there: %v", err)
	}
	if got := entries(t, dir); len(got) != 1 || got[0] != "local" {
		t.Fatalf("the folder holds %v, want the local plugin only", got)
	}
}

// TestProtocolTwosManifestKeys (docs/decisions/plugins.md#protocol-versions-and-strict-manifests,
// docs/decisions/plugins.md#declared-contributions): protocol 2's keys run only under protocol = 2,
// so no manifest half-works on an AutoDoc that speaks 1; an unknown key at any level disables the
// plugin, naming it; each key's own rules hold. A 0209 manifest still runs, and a valid card and
// service are listed enabled.
func TestProtocolTwosManifestKeys(t *testing.T) {
	t.Parallel()
	const head = "kind = \"dialog\"\ncommand = [\"x\"]\n"
	const svc = "kind = \"service\"\nprotocol = 2\ncommand = [\"x\"]\n"
	for _, c := range []struct{ toml, reason string }{
		{"protocol = 1\n" + head, ""}, // 0209's
		{"protocol = 2\n" + head + "[dialog]\nmodal = false\nwidth = 30\n[feed]\ndocument = true\n[[commands]]\nid = \"toggle\"\ntitle = \"Toggle\"\nkey = \"s\"\n", ""},
		{svc + "start = \"launch\"\n", ""},
		{svc + "[feed]\ndocument = true\n", ""},
		{"protocol = 1\n" + head + "[feed]\ndocument = true\n", "declares [feed]: needs protocol = 2"},
		{"protocol = 1\n" + head + "[dialog]\nmodal = false\n", "declares [dialog] modal: needs protocol = 2"},
		{"protocol = 1\n" + head + "[[commands]]\nid = \"a\"\ntitle = \"A\"\n", "declares [[commands]]: needs protocol = 2"},
		{"protocol = 1\nkind = \"service\"\ncommand = [\"x\"]\nstart = \"launch\"\n", `declares kind = "service": needs protocol = 2`},
		{"protocol = 1\n" + head + "colour = \"red\"\n", `unknown key "colour"`},
		{"protocol = 1\n" + head + "[dialog]\ncolour = \"red\"\n", `unknown key "dialog.colour"`},
		{"protocol = 2\n" + head + "[feed]\ndiffs = true\n", `unknown key "feed.diffs"`},
		{"protocol = 2\n" + head + "[[commands]]\nid = \"a\"\ntitle = \"A\"\nletter = \"a\"\n", `unknown key "commands.letter"`},
		{svc + "start = \"launch\"\n[dialog]\nwidth = 30\n", "[dialog]: a service has no dialog"},
		{"protocol = 2\n" + head + "start = \"launch\"\n", "start: only a service starts on its own"},
		{svc + "start = \"boot\"\n", `start "boot": want use or launch`},
		{svc, `start = "use": nothing would start it (no command, no feed)`},
		{"protocol = 2\n" + head + "[dialog]\nmodal = false\nesc = \"hide\"\n", "[dialog] esc: a card's Esc closes its panel, and its plugin runs on"},
		{"protocol = 2\n" + head + "[dialog]\nmodal = false\nesc = \"close\"\n", "[dialog] esc: a card's Esc closes its panel, and its plugin runs on"},
		{"protocol = 2\n" + head + "[[commands]]\nid = \"A\"\ntitle = \"A\"\n", `command id "A": want lower-case`},
		{"protocol = 2\n" + head + "[[commands]]\nid = \"a\"\ntitle = \"A\"\n[[commands]]\nid = \"a\"\ntitle = \"B\"\n", `command id "a": twice`},
		{"protocol = 2\n" + head + "[[commands]]\nid = \"a\"\n", `command "a": no title`},
		{"protocol = 2\n" + head + "[[commands]]\nid = \"a\"\ntitle = \"A\"\nkey = \"ab\"\n", `command "a": key "ab": want one letter or digit`},
		{"protocol = 2\n" + head + "[[commands]]\nid = \"a\"\ntitle = \"A\"\nkey = \"s\"\n[[commands]]\nid = \"b\"\ntitle = \"B\"\nkey = \"s\"\n", `command "b": key "s" is "a"'s already`},
	} {
		dir := filepath.Join(t.TempDir(), "p")
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "plugin.toml"), []byte("name = \"p\"\n"+c.toml), 0o644)
		e := readPlugin(dir)
		if c.reason == "" && e.reason != "" || c.reason != "" && !strings.HasPrefix(e.reason, c.reason) {
			t.Errorf("%q: reason %q, want %q", c.toml, e.reason, c.reason)
		}
	}
}

// textAt is where text is on the screen: its column and row, -1 when it is not there.
func (r *running) textAt(text string) (x, y int) {
	for i, line := range strings.Split(r.s.String(), "\n") {
		if j := strings.Index(line, text); j >= 0 {
			return len([]rune(line[:j])), i
		}
	}
	return -1, -1
}

// TestACardTakesTheKeysOnlyWhenFocused (docs/decisions/plugins.md#cards): a non-modal card opens in
// its panel beside the page without taking the keys; a click on it focuses it, the plugin told
// plugin.focus true, and its keys go to the plugin; Esc gives them back to the editor, plugin.focus
// false, and closes the panel, the plugin told plugin.hide and running on.
func TestACardTakesTheKeysOnlyWhenFocused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installPlugin2(t, dir, "card", "dialog", "echo", "[dialog]\nmodal = false\nwidth = 36\nheight = 8\nplacements = [\"top-right\"]\n")
	r, logs := pluginTUI(t, dir)
	run := r.openPlugin("card")
	r.waitShown(t, "dark")
	r.waitShown(t, "p2")
	r.s.WaitForText(t, "┌ Card")

	r.keys(t, key('i'), key('Q'))
	r.s.WaitFor(t, "the editor took the keys", func(string) bool { return strings.Contains(r.editorText(), "Q") })
	if strings.Contains(r.s.String(), "key Q") {
		t.Fatalf("a card that was not focused took a key:\n%s", r.s)
	}
	r.keys(t, esc())

	x, y := r.textAt("open ")
	r.keys(t, tuicore.MouseEvent{Kind: tuicore.MousePress, Button: tuicore.MouseLeft, X: x, Y: y},
		tuicore.MouseEvent{Kind: tuicore.MouseRelease, Button: tuicore.MouseLeft, X: x, Y: y})
	r.waitShown(t, "focus true")
	r.keys(t, key('z'))
	r.waitShown(t, "key z")
	before := r.editorText()

	r.keys(t, esc())
	waitSaid(t, logs, "card", "hide")
	if got := said(t, logs, "card"); !slices.Contains(got, "focus false") {
		t.Fatalf("Esc did not give the keys back: the plugin said %q", got)
	}
	if onLoop(r, func() bool { return r.h.panelOpen[cardPanelID("card")] }) {
		t.Fatalf("Esc left the card's panel open:\n%s", r.s)
	}
	select {
	case <-run.exited:
		t.Fatal("Esc stopped the card's plugin")
	case <-time.After(300 * time.Millisecond):
	}
	r.keys(t, key('i'), key('W'))
	r.s.WaitFor(t, "the editor has the keys again", func(string) bool { return strings.Contains(r.editorText(), "W") })
	if slices.Contains(said(t, logs, "card"), "key W ctrl=false") || !strings.Contains(before, "Q") {
		t.Fatalf("after Esc the card still took keys: it said %q", said(t, logs, "card"))
	}
}

// TestTheHostKeepsOnlyTheNewestDocumentWaiting (docs/decisions/plugins.md#the-document-feed): with
// the plugin reading nothing, 50 documents among keys and commands leave one document waiting, the
// newest, at the tail of what came before it; the keys and commands all wait, in order. Documents
// never count toward the queue's bound, and anything else past it is a plugin not reading.
func TestTheHostKeepsOnlyTheNewestDocumentWaiting(t *testing.T) {
	t.Parallel()
	q := newOutQueue()
	var want []string
	for i := 1; i <= 50; i++ {
		if !q.push(outNote{plugin.MethodDocument, plugin.DocumentParams(plugin.Document{Path: "a.md", Version: i})}) {
			t.Fatalf("document %d refused", i)
		}
		// the newer document takes the tail as it is sent; the one waiting goes
		want = append(slices.DeleteFunc(want, func(s string) bool { return strings.HasPrefix(s, "document") }),
			fmt.Sprintf("document v%d", i))
		k := outNote{plugin.MethodKey, plugin.KeyParams(plugin.Key{Key: fmt.Sprint(i)})}
		c := outNote{plugin.MethodCommand, plugin.CommandParams(fmt.Sprintf("c%d", i))}
		q.push(k)
		q.push(c)
		want = append(want, "key "+fmt.Sprint(i), fmt.Sprintf("command c%d", i))
	}
	if all, docs := q.waiting(); all != 101 || docs != 1 {
		t.Fatalf("%d waiting, %d documents; want 101 and 1", all, docs)
	}
	q.close()
	var got []string
	for {
		n, ok := q.pop()
		if !ok {
			break
		}
		switch n.method {
		case plugin.MethodDocument:
			d, _ := plugin.ReadDocument(n.params)
			got = append(got, fmt.Sprintf("document v%d", d.Version))
		case plugin.MethodKey:
			k, _ := plugin.ReadKey(n.params)
			got = append(got, "key "+k.Key)
		case plugin.MethodCommand:
			id, _ := plugin.ReadCommand(n.params)
			got = append(got, "command "+id)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sent in the order\n%q\nwant\n%q", got, want)
	}

	full := newOutQueue()
	for i := 0; i < pluginQueue; i++ {
		if !full.push(outNote{plugin.MethodKey, nil}) {
			t.Fatalf("key %d refused under the bound", i)
		}
	}
	if !full.push(outNote{plugin.MethodDocument, nil}) {
		t.Error("a document refused at the bound: documents do not count toward it")
	}
	if full.push(outNote{plugin.MethodKey, nil}) {
		t.Error("a key past the bound was taken")
	}
}

// TestAClosedQueueTakesNothingMore: once the queue is closed (the plugin stopping), a push is
// refused, a document as well as any other notification, though the queue is empty and far under
// its bound; the sender, popping, hears it is done at once with nothing to send.
func TestAClosedQueueTakesNothingMore(t *testing.T) {
	t.Parallel()
	q := newOutQueue()
	q.close()
	for _, n := range []outNote{
		{plugin.MethodKey, plugin.KeyParams(plugin.Key{Key: "a"})},
		{plugin.MethodCommand, plugin.CommandParams("c")},
		{plugin.MethodDocument, plugin.DocumentParams(plugin.Document{Path: "a.md", Version: 1})},
	} {
		if q.push(n) {
			t.Errorf("a closed queue took a %s", n.method)
		}
	}
	if all, docs := q.waiting(); all != 0 || docs != 0 {
		t.Fatalf("a closed queue holds %d, %d documents; want none", all, docs)
	}
	if n, ok := q.pop(); ok {
		t.Fatalf("a closed, empty queue handed the sender a %s", n.method)
	}
}

// TestPluginCommandsOnTheSpcPCard
// (docs/decisions/plugins.md#plugin-commands-and-the-spc-p-chooser): SPC p chooses a plugin, then
// its card lists its commands with their letters; a letter runs its command, starting the plugin
// first and sending the command once it has opened, and a card's command focuses it. A letter is
// unique within its plugin only: alpha and beta both have s, and gamma has h as alpha does. A
// card's toggle is the host's, and never sent to the plugin: it shows a hidden card, focused; it
// hides a shown one, its plugin running on (docs/decisions/plugins.md#plugin-sessions: Turn off
// stops it); and it starts one that is off.
func TestPluginCommandsOnTheSpcPCard(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installPlugin2(t, dir, "alpha", "dialog", "echo", "[dialog]\nmodal = false\nwidth = 36\nheight = 8\n"+
		"[[commands]]\nid = \"toggle\"\ntitle = \"Show the card\"\nkey = \"s\"\n"+
		"[[commands]]\nid = \"hello\"\ntitle = \"Say hello\"\nkey = \"h\"\n")
	installPlugin2(t, dir, "beta", "dialog", "echo", "[dialog]\nwidth = 36\nheight = 8\n"+
		"[[commands]]\nid = \"x\"\ntitle = \"Do x\"\nkey = \"s\"\n")
	// gamma's folder is listed first, but the chooser lists by name: alpha, beta, gamma
	installPlugin2(t, dir, "gamma", "dialog", "echo", "[[commands]]\nid = \"g\"\ntitle = \"Do g\"\nkey = \"h\"\n")
	if err := os.Rename(filepath.Join(dir, "gamma"), filepath.Join(dir, "0-gamma")); err != nil {
		t.Fatal(err)
	}
	r, logs := pluginTUI(t, dir)

	r.leader(t, 'p')
	r.s.WaitForText(t, "SPC p — plugins")
	for _, want := range []string{"›    Alpha  2 commands", "Beta   1 command", "Gamma  1 command"} {
		r.s.WaitForText(t, want)
	}
	r.keys(t, esc())
	r.s.WaitFor(t, "Esc closed the chooser", func(sc string) bool { return !strings.Contains(sc, "SPC p — plugins") })
	r.pluginCardOf(t, "gamma")
	r.s.WaitForText(t, "h  Do g") // gamma's h, alpha's too
	r.keys(t, backspace())        // back to the chooser
	r.s.WaitForText(t, "SPC p — plugins")
	r.keys(t, esc())
	r.pluginCardOf(t, "beta")
	r.s.WaitForText(t, "s  Do x") // beta's s, alpha's too
	r.keys(t, esc())
	r.pluginCardOf(t, "alpha")
	for _, want := range []string{"s  Show the card", "h  Say hello"} {
		r.s.WaitForText(t, want)
	}
	r.keys(t, key('h')) // alpha is not running: started, then told
	r.waitShown(t, "command hello")
	r.waitShown(t, "focus true") // a card's command focuses it
	r.keys(t, key('z'))
	r.waitShown(t, "key z")

	r.keys(t, esc()) // the keys back to the editor; the card's panel closes, its plugin runs on
	waitSaid(t, logs, "alpha", "focus false")
	waitSaid(t, logs, "alpha", "hide")
	run := onLoop(r, func() *pluginRun { return r.h.plugins.running["alpha"] })
	r.pluginCardOf(t, "alpha")
	r.keys(t, key('s')) // toggle, the card hidden: shown again, focused
	waitSaid(t, logs, "alpha", "show")
	waitCount(t, logs, "alpha", "focus true", 2)
	r.keys(t, key('y'))
	r.waitShown(t, "key y")
	if onLoop(r, func() *pluginRun { return r.h.plugins.running["alpha"] }) != run {
		t.Fatal("the toggle on a hidden card started its plugin again")
	}

	r.keys(t, esc())
	waitCount(t, logs, "alpha", "hide", 2)
	r.s.WaitFor(t, "the panel closed", func(string) bool { return !onLoop(r, func() bool { return r.h.panelOpen[cardPanelID("alpha")] }) })
	r.openPlugin("alpha") // its menu entry: shown, the keys left with the editor
	r.s.WaitFor(t, "the panel open", func(string) bool { return onLoop(r, func() bool { return r.h.panelOpen[cardPanelID("alpha")] }) })
	r.pluginCardOf(t, "alpha")
	// toggle, the card shown: hidden, its plugin running on (docs/decisions/plugins.md#cards)
	r.keys(t, key('s'))
	waitCount(t, logs, "alpha", "hide", 3)
	r.s.WaitFor(t, "the panel closed", func(string) bool { return !onLoop(r, func() bool { return r.h.panelOpen[cardPanelID("alpha")] }) })
	if onLoop(r, func() *pluginRun { return r.h.plugins.running["alpha"] }) != run {
		t.Fatal("the toggle on a shown card replaced its plugin")
	}
	select {
	case <-run.exited:
		t.Fatal("the toggle on a shown card stopped its plugin")
	default:
	}
	onLoop(r, func() bool { r.h.plugins.pluginEntry(pluginTarget("alpha", targetClose)); return true }) // Plugins › Turn off
	select {
	case <-run.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("Turn off did not stop the plugin")
	}
	r.pluginCardOf(t, "alpha")
	r.keys(t, key('s')) // toggle, the card off: started, focused
	r.s.WaitFor(t, "started again", func(string) bool {
		again := onLoop(r, func() *pluginRun { return r.h.plugins.running["alpha"] })
		return again != nil && again != run
	})
	r.waitShown(t, "focus true")
	if slices.Contains(said(t, logs, "alpha"), "command toggle") {
		t.Fatalf("the host's toggle was sent to the plugin: %q", said(t, logs, "alpha"))
	}
	r.keys(t, key('w'))
	r.waitShown(t, "key w")
}

// TestAPreferenceRebindsAPluginCommand: tui.plugin.<name>.key.<id> overrides the manifest's letter
// on the plugin's card; "" unbinds a command. Two of one plugin's commands wanting a letter (an
// override, as a manifest refuses it): the first in the manifest keeps it, and the other is listed
// unbound with why.
func TestAPreferenceRebindsAPluginCommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installPlugin2(t, dir, "alpha", "dialog", "echo", "[dialog]\nwidth = 36\nheight = 8\n"+
		"[[commands]]\nid = \"a\"\ntitle = \"Do a\"\nkey = \"s\"\n"+
		"[[commands]]\nid = \"hello\"\ntitle = \"Say hello\"\nkey = \"h\"\n"+
		"[[commands]]\nid = \"twin\"\ntitle = \"Do twin\"\nkey = \"t\"\n")
	installPlugin2(t, dir, "beta", "dialog", "echo", "[dialog]\nwidth = 36\nheight = 8\n"+
		"[[commands]]\nid = \"x\"\ntitle = \"Do x\"\nkey = \"s\"\n")
	r, _ := pluginTUIWith(t, dir, map[string]string{"tui.plugin.beta.key.x": "b", "tui.plugin.alpha.key.hello": "",
		"tui.plugin.alpha.key.twin": "s"})
	r.pluginCardOf(t, "alpha")
	for _, want := range []string{"s  Do a", "Say hello — unbound in the preferences", "Do twin — s is taken by Do a"} {
		r.s.WaitForText(t, want)
	}
	r.keys(t, esc())
	r.pluginCardOf(t, "beta")
	r.s.WaitForText(t, "b  Do x")
	r.keys(t, key('b'))
	r.waitShown(t, "command x")
}

// said is what the test plugin named has said so far, from its log: each line it drew, in order.
func said(t *testing.T, logs, name string) []string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(logs, name+".log"))
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if s, ok := strings.CutPrefix(l, "said: "); ok {
			out = append(out, s)
		}
	}
	return out
}

// waitCount waits until the plugin has said line n times.
func waitCount(t *testing.T, logs, name, line string, n int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		got := said(t, logs, name)
		c := 0
		for _, s := range got {
			if s == line {
				c++
			}
		}
		if c >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s said %q %d times, not %d; it said %q", name, line, c, n, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitLogged waits until the plugin's log holds every one of want, as the host or the plugin wrote it.
func waitLogged(t *testing.T, logs, name string, want ...string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		b, _ := os.ReadFile(filepath.Join(logs, name+".log"))
		if !slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(string(b), w) }) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s's log never held all of %q:\n%s", name, want, b)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitSaid waits until the plugin has said a line starting with prefix, and returns what it said.
func waitSaid(t *testing.T, logs, name, prefix string) []string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		got := said(t, logs, name)
		if slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, prefix) }) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never said %q; it said %q", name, prefix, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func docsIn(lines []string) []string {
	return slices.DeleteFunc(slices.Clone(lines), func(s string) bool { return !strings.HasPrefix(s, "doc ") })
}

// TestTheDocumentFeed (docs/decisions/plugins.md#the-document-feed): a plugin that declares the
// feed is sent the note when it starts, then once per pause in editing: the editor's own text,
// unsaved, with the cursor and the selection in its columns (grapheme clusters, from 1), the
// version rising with each edit. A note too large for the link is sent too large. A plugin that did
// not declare the feed is never sent it.
func TestTheDocumentFeed(t *testing.T) {
	// Serial: it holds a 1 MiB document, which golib's editor lays out whole on SetValue (about
	// 5 GB under -race), so two such cells at once pass a gate lane's memory. It runs in parallel
	// again once the editor lays out only what it shows (the AM-6 memory fix in golib).
	dir := t.TempDir()
	installPlugin2(t, dir, "stats", "dialog", "echo", "[dialog]\nmodal = false\nwidth = 60\nheight = 6\n[feed]\ndocument = true\n")
	installPlugin2(t, dir, "quiet", "dialog", "echo", "[dialog]\nmodal = false\nwidth = 30\nheight = 4\nplacements = [\"bottom-left\"]\n")
	// a pause longer than a slow (-race) runner takes between two keys of one burst, so the burst is
	// one document whatever the runner; the debounce is the same code at any length
	const delay = time.Second
	tune(t).pluginFeed = delay
	r, logs := pluginTUI(t, dir)
	// any feed the start scheduled has fired, to nobody: the one sent now is the plugin's start's
	time.Sleep(3 * delay)
	onLoop(r, func() bool { r.h.plugins.openPlugin("stats"); r.h.plugins.openPlugin("quiet"); return true })
	first := docsIn(waitSaid(t, logs, "stats", "doc "))
	if len(first) != 1 || !strings.HasPrefix(first[0], `doc "" v`) || !strings.Contains(first[0], `"" at 1:1 large=false`) {
		t.Fatalf("the document at start: %q", first)
	}
	onLoop(r, func() bool { r.h.p.Call("editor", "forceActiveFocus"); return true })

	r.keys(t, key('i'), key('h'), key('é'), key('l'), key('l'), key('o'), esc())
	// the keys are injected, not yet all handled: the version is read once the editor has them all
	r.s.WaitFor(t, "the burst typed", func(string) bool {
		return onLoop(r, func() bool { return r.h.core.Value() == "héllo" && r.h.core.Mode().String() == "NORMAL" })
	})
	waitSaid(t, logs, "stats", `doc "" v`+fmt.Sprint(onLoop(r, func() int { return r.h.pageVersion })))
	time.Sleep(2 * delay) // nothing more comes of that burst
	got := docsIn(said(t, logs, "stats"))
	if len(got) != 2 || !strings.Contains(got[1], `"héllo" at 1:5 large=false`) {
		t.Fatalf("one document for the burst, the text typed and the cursor on o (column 5): %q", got)
	}
	v1, v2 := version(t, got[0]), version(t, got[1])
	if v2 <= v1 {
		t.Fatalf("the version did not rise: %d then %d", v1, v2)
	}

	r.keys(t, key('v'), key('h'), key('h')) // the selection: é, l, l — columns 2 to 4, its end after it
	waitSaid(t, logs, "stats", `doc "" v`+fmt.Sprint(v2)+` "héllo" at 1:3 sel 1:3-1:6`)
	r.keys(t, esc())

	// over the link's limit, in lines as a note has them (one line of a megabyte lays out slowly)
	big := strings.Repeat(strings.Repeat("x", 79)+"\n", plugin.MaxMessageBytes/80+1)
	onLoop(r, func() bool { r.h.editor.SetValue(big); r.h.edited(); return true })
	waitSaid(t, logs, "stats", `doc "" v`+fmt.Sprint(v2+1)+` "" at 0:0 large=true`)

	if q := docsIn(said(t, logs, "quiet")); len(q) != 0 {
		t.Fatalf("a plugin that did not declare the feed was sent it: %q", q)
	}
}

func version(t *testing.T, doc string) int {
	t.Helper()
	var v int
	if _, err := fmt.Sscanf(doc[strings.Index(doc, " v")+2:], "%d", &v); err != nil {
		t.Fatalf("no version in %q", doc)
	}
	return v
}

// TestServicesStartOnUseOrAtLaunch (docs/decisions/plugins.md#services): a service has no surface.
// One that starts on use is not running until its command, which it is then sent, or the first
// event of its feed; one that starts at launch runs with the TUI. Each is opened with no size.
//
// The page shown at start is the feed's first event (docs/decisions/plugins.md#the-document-feed:
// sent when a note opens), so onfeed starts the seams' pluginFeed after it. The cell holds that send (the
// delay an hour) while it looks for onfeed not running, then puts the delay back and types: the
// edit's send replaces the held one, and onfeed starts with it. Asserting "not running" against the
// real 300 ms raced the debounce, and a slow (-race, GUI) runner lost.
func TestServicesStartOnUseOrAtLaunch(t *testing.T) {
	t.Parallel()
	tune(t).pluginFeed = time.Hour // before the TUI starts: its loop reads its own copy from then on
	dir := t.TempDir()
	installPlugin2(t, dir, "oncmd", "service", "echo", "[[commands]]\nid = \"run\"\ntitle = \"Run\"\nkey = \"r\"\n")
	installPlugin2(t, dir, "onfeed", "service", "echo", "[feed]\ndocument = true\n")
	installPlugin2(t, dir, "atstart", "service", "echo", "start = \"launch\"\n[[commands]]\nid = \"run\"\ntitle = \"Run\"\n")
	// allowed before (pluginlaunch.go): it starts with the TUI, unasked
	r, logs := pluginTUIWith(t, dir, map[string]string{prefLuaGrants: `{"plugin:atstart":{"launch":true}}`})
	waitSaid(t, logs, "atstart", "open 0x0 dark")
	if running := onLoop(r, func() []string { return slices.Sorted(maps.Keys(r.h.plugins.running)) }); !reflect.DeepEqual(running, []string{"atstart"}) {
		t.Fatalf("running at start: %v, want atstart alone", running)
	}

	r.pluginCardOf(t, "oncmd")
	r.keys(t, key('r'))
	got := waitSaid(t, logs, "oncmd", "command run")
	if !reflect.DeepEqual(got[len(got)-1:], []string{"command run"}) || !strings.HasPrefix(got[0], "open 0x0 dark") {
		t.Fatalf("oncmd said %q: want it opened with no size, then the command", got)
	}
	if strings.Contains(r.s.String(), "open 0x0") {
		t.Fatalf("a service drew on the screen:\n%s", r.s)
	}

	if onLoop(r, func() bool { return r.h.plugins.running["onfeed"] != nil }) {
		t.Fatal("onfeed runs before its feed's first event")
	}
	onLoop(r, func() bool { r.h.seams.pluginFeed = defaultSeams.pluginFeed; return true }) // on the loop, which reads it
	r.keys(t, key('i'), key('k'), esc())
	waitSaid(t, logs, "onfeed", `doc "" v`)
}

// TestTheInstallConfirmationListsWhatIsDeclared (docs/decisions/plugins.md#declared-contributions):
// after the risk, the question says what the manifest declares: a card or a service and when it
// starts, the feed, and the commands with their letters; a 0209 dialog declares nothing more.
func TestTheInstallConfirmationListsWhatIsDeclared(t *testing.T) {
	t.Parallel()
	read := func(toml string) manifest {
		dir := filepath.Join(t.TempDir(), "p")
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "plugin.toml"), []byte(toml), 0o644)
		e := readPlugin(dir)
		if e.reason != "" {
			t.Fatalf("%q: %s", toml, e.reason)
		}
		return e.m
	}
	card := read("name = \"stats\"\nkind = \"dialog\"\nprotocol = 2\ncommand = [\"x\"]\n[dialog]\nmodal = false\n[feed]\ndocument = true\n" +
		"[[commands]]\nid = \"toggle\"\ntitle = \"Show / hide the stats\"\nkey = \"s\"\n[[commands]]\nid = \"copy\"\ntitle = \"Copy\"\n")
	q := pluginQuestion(inEnglish{}.Trf, &candidate{m: card, repo: "file:///x", commit: "abc"}, "Doc stats")
	want := "Declares:  a card beside the page · reads the open note's text (feed) · commands: Show / hide the stats (s on its SPC p card), Copy"
	if !strings.HasSuffix(q, want+"\n\n"+auditNote) || strings.Index(q, pluginRisk) > strings.Index(q, "Declares:") {
		t.Errorf("a card's question:\n%s\nwant it to end, after the risk, with\n%s, then the audit note", q, want)
	}
	svc := read("name = \"svc\"\nkind = \"service\"\nprotocol = 2\nstart = \"launch\"\ncommand = [\"x\"]\n")
	if got := pluginDeclares(&svc); got != "a service, with no surface · starts with AutoDoc" {
		t.Errorf("a service at launch: %q", got)
	}
	use := read("name = \"svc\"\nkind = \"service\"\nprotocol = 2\ncommand = [\"x\"]\n[feed]\ndocument = true\n")
	if got := pluginDeclares(&use); got != "a service, with no surface · starts on first use · reads the open note's text (feed)" {
		t.Errorf("a service on use: %q", got)
	}
	old := read("name = \"tetris\"\nkind = \"dialog\"\nprotocol = 1\ncommand = [\"x\"]\n")
	if q := pluginQuestion(inEnglish{}.Trf, &candidate{m: old}, "Tetris"); strings.Contains(q, "Declares") {
		t.Errorf("a 0209 dialog declares something:\n%s", q)
	}
}

// TestThePluginReferenceKeepsUp (docs/decisions/plugins.md#the-published-reference):
// docs/plugins.md is the published reference. Every notification the protocol defines (each
// plugin.Method* constant, read from the source) is documented, and every manifest sample in it
// runs: it decodes, strictly, with no reason against it, as a whole plugin.toml. One sample
// declares editor menu rows ([[menu]], protocol 11), and one a card's window icons ([window],
// protocol 12).
func TestThePluginReferenceKeepsUp(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../docs/plugins.md")
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "../plugin/protocol.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	methods := 0
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, s := range g.Specs {
			v := s.(*ast.ValueSpec)
			for i, n := range v.Names {
				if !strings.HasPrefix(n.Name, "Method") || i >= len(v.Values) {
					continue
				}
				lit, ok := v.Values[i].(*ast.BasicLit)
				if !ok {
					continue
				}
				methods++
				if name := strings.Trim(lit.Value, `"`); !strings.Contains(string(doc), "`"+name+"`") {
					t.Errorf("%s (%s) is not in docs/plugins.md", n.Name, name)
				}
			}
		}
	}
	if methods < 22 { // thirteen the host sends, nine the plugin sends
		t.Fatalf("read %d Method constants from protocol.go: the reader is not seeing them", methods)
	}

	samples := regexp.MustCompile("(?s)```toml\n(.*?)```").FindAllSubmatch(doc, -1)
	if len(samples) != 6 {
		t.Fatalf("%d manifest samples, want 6 (a dialog, a card, a service, a card with a table, a dialog with editor menu rows, a card with window icons)", len(samples))
	}
	kinds, menus, windows := map[string]bool{}, 0, 0
	for _, m := range samples {
		dir := filepath.Join(t.TempDir(), "p")
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "plugin.toml"), m[1], 0o644)
		e := readPlugin(dir)
		if e.reason != "" {
			t.Errorf("a sample does not run (%s):\n%s", e.reason, m[1])
			continue
		}
		if len(e.m.Menus) > 0 && e.m.Protocol >= 11 {
			menus++
		}
		if len(e.m.Window.Controls) > 0 && e.m.Protocol >= 12 && e.m.Card() {
			windows++
		}
		switch {
		case e.m.Service():
			kinds["service "+e.m.Start] = true
		case e.m.Card():
			kinds["card"] = true
		default:
			kinds["dialog"] = true
		}
	}
	if want := map[string]bool{"dialog": true, "card": true, "service use": true}; !reflect.DeepEqual(kinds, want) {
		t.Errorf("the samples are %v, want %v", kinds, want)
	}
	if menus != 1 {
		t.Errorf("%d samples declare [[menu]] rows at protocol 11, want 1", menus)
	}
	if windows != 1 {
		t.Errorf("%d samples are a card declaring [window] controls at protocol 12, want 1", windows)
	}
}

// TestThePythonExampleSpeaksTheProtocol (docs/decisions/plugins.md#the-published-reference):
// examples/python/echo_plugin.py, with no AutoDoc code, runs as a card: opened at protocol 2, a
// command, and the feed. It needs python3 with msgpack (AUTODOC_TEST_PYTHON names another
// interpreter); without one it is skipped, saying so.
func TestThePythonExampleSpeaksTheProtocol(t *testing.T) {
	t.Parallel()
	py := os.Getenv("AUTODOC_TEST_PYTHON")
	if py == "" {
		py = "python3"
	}
	if err := exec.Command(py, "-c", "import msgpack").Run(); err != nil {
		t.Skipf("no %s with msgpack (%v): set AUTODOC_TEST_PYTHON to one", py, err)
	}
	src, err := filepath.Abs("../examples/python")
	if err != nil {
		t.Fatal(err)
	}
	m, err := os.ReadFile(filepath.Join(src, "plugin.toml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "py-echo")
	_ = os.MkdirAll(p, 0o755)
	manifest := strings.Replace(string(m), `command  = ["python3", "echo_plugin.py"]`,
		fmt.Sprintf("command  = [%q, %q]", py, filepath.Join(src, "echo_plugin.py")), 1)
	_ = os.WriteFile(filepath.Join(p, "plugin.toml"), []byte(manifest), 0o644)
	r, logs := pluginTUI(t, dir)
	r.openPlugin("py-echo")
	r.waitShown(t, "dark p2")
	waitSaid(t, logs, "py-echo", "doc draft v")
	r.pluginCardOf(t, "py-echo") // opened from its menu, the card took no keys: the page has them
	r.keys(t, key('c'))
	waitSaid(t, logs, "py-echo", "command clear")
	r.keys(t, esc())
	r.keys(t, key('i'), key('h'), key('i'), key(' '), key('y'), key('o'), esc())
	waitSaid(t, logs, "py-echo", "doc draft v")
	r.s.WaitFor(t, "two words fed", func(string) bool {
		return slices.ContainsFunc(said(t, logs, "py-echo"), func(s string) bool { return strings.Contains(s, " 2 words at 1:5") })
	})
}

// TestPluginCommandsAreCatalogEntries (docs/decisions/plugins.md#one-command-catalog,
// docs/decisions/plugins.md#keys-and-help-read-the-catalog): a runnable plugin's [[commands]] are
// catalog entries, plugin.<name>.<id>, with no ':' name; F1 lists them with their keys (SPC p, the
// plugin, the letter); run by id they run the plugin's command; the folder read anew without the
// plugin takes them out, and SPC p with them. A plugin that cannot run has none.
func TestPluginCommandsAreCatalogEntries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installPlugin2(t, dir, "alpha", "dialog", "echo", "[dialog]\nwidth = 36\nheight = 8\n"+
		"[[commands]]\nid = \"hello\"\ntitle = \"Say hello\"\nkey = \"h\"\n[[commands]]\nid = \"quiet\"\ntitle = \"Stay quiet\"\n")
	installPlugin2(t, dir, "broken", "dialog", "echo", "[[commands]]\nid = \"Bad\"\ntitle = \"Bad\"\n")
	r, _ := pluginTUI(t, dir)
	got := onLoop(r, func() []string {
		var out []string
		for _, e := range r.h.cat.Entries() {
			if e.Source == feature.SourcePlugin {
				out = append(out, fmt.Sprintf("%s %s %q %q", e.ID, e.Owner, e.Title, r.h.cat.Owned(e.ID)))
			}
		}
		return out
	})
	if want := []string{`plugin.alpha.hello alpha "Alpha: Say hello" []`, `plugin.alpha.quiet alpha "Alpha: Stay quiet" []`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the plugin entries: %q, want %q", got, want)
	}
	r.s.WaitFor(t, "F1 names the letters", func(string) bool {
		help := strings.Join(strings.Fields(onLoop(r, func() string { return r.h.helpNow })), " ")
		return strings.Contains(help, "the plugins' (SPC p) plugin.alpha.hello — · SPC p › Alpha h · Alpha: Say hello")
	})
	if err := onLoop(r, func() error { return r.h.cat.Run("plugin.alpha.hello", nil) }); err != nil {
		t.Fatal(err)
	}
	r.waitShown(t, "command hello")
	run := onLoop(r, func() *pluginRun { p := r.h.plugins.running["alpha"]; p.close(""); return p })
	select { // its process works in its folder until it exits: Windows won't remove the folder before
	case <-run.shutDone:
	case <-time.After(decltest.WaitTimeout):
		t.Fatal("alpha's run never ended after its close")
	}
	if err := os.RemoveAll(filepath.Join(dir, "alpha")); err != nil {
		t.Fatal(err)
	}
	onLoop(r, func() bool { r.h.plugins.loadPlugins(); return true })
	if e := onLoop(r, func() *feature.Entry { return r.h.cat.Lookup("plugin.alpha.hello") }); e != nil {
		t.Fatalf("a removed plugin's command stayed: %+v", e)
	}
	r.leader(t, 'p')
	r.s.WaitForText(t, "no plugin has commands yet")
}

// A Plugins menu entry that starts nothing says why: none ("no plugins yet") does nothing; a key no
// plugin has says so; a plugin refused when it was read says its reason. A theme golib does not
// know is sent with no colours, its name kept.
func TestAPluginEntryThatStartsNothingSaysWhy(t *testing.T) {
	t.Parallel()
	r := runTUI(t, NewSession("unused", nil), Options{})
	refused := pluginEntry{dir: "/plugins/broken", m: manifest{Name: "broken"}, reason: "it speaks protocol 9"}
	onLoop(r, func() bool {
		r.h.plugins.pluginList = []pluginEntry{refused}
		r.h.plugins.openPlugin("")
		r.h.plugins.openPlugin("nosuch")
		r.h.plugins.openPlugin(refused.key())
		return true
	})
	r.waitNoticed(t, "no plugin nosuch")
	r.waitNoticed(t, "broken — it speaks protocol 9")
	if n := onLoop(r, func() int { return len(r.h.plugins.running) }); n != 0 {
		t.Fatalf("%d plugins started from entries that start nothing", n)
	}
	if onLoop(r, func() bool {
		return slices.ContainsFunc(r.h.noticeLog.Items, func(n feature.Notice) bool { return n.Text == "no plugin " })
	}) {
		t.Error(`the empty entry ("no plugins yet") looked for a plugin named ""`)
	}
	th := onLoop(r, func() plugin.Theme { r.h.theme = "no-such-theme"; return r.h.plugins.pluginTheme() })
	if th.Name != "no-such-theme" || th.Colors == nil || len(th.Colors) != 0 {
		t.Errorf("an unknown theme was sent as %+v, want its name and no colours, {} not null", th)
	}
}
