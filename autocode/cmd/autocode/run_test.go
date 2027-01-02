package main

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/yongjohnlee80/autodoc/app"
	"github.com/yongjohnlee80/autodoc/autocode/i18n"
	"github.com/yongjohnlee80/autodoc/autocode/start"
	"github.com/yongjohnlee80/autodoc/autocode/tree"
	"github.com/yongjohnlee80/autodoc/tui"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	tuicore "github.com/yongjohnlee80/golib/tui"
)

// asAutodoc, set, has this test binary be the installed autodoc.
const asAutodoc = "AUTOCODE_TEST_AS_AUTODOC"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == tui.SessionHostFlag { // a session's process: AutoCode's own binary
		_ = os.Setenv(asAutodoc, "1") // which its clean environment has not, for the autodoc it asks
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	}
	if os.Getenv(asAutodoc) != "" {
		os.Exit(app.Main(context.Background(), os.Args[1:], app.Options{Version: "v0.0.0-test"}))
	}
	os.Exit(m.Run())
}

// daemon starts the installed autodoc's daemon, on folders of the test's own.
func daemon(t *testing.T) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ac") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	if runtime.GOOS == "windows" {
		sock = `\\.\pipe\` + filepath.Base(dir)
	}
	cfg := filepath.Join(dir, "config.toml")
	body := fmt.Sprintf("[server]\nsocket = %q\nstate_dir = %q\ndata_dir = %q\n", sock, filepath.Join(dir, "state"), filepath.Join(dir, "state"))
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(asAutodoc, "1")
	t.Setenv(app.EnvConfig, cfg)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	serve := exec.Command(exe, "--config", cfg, "--serve")
	serve.Stdout, serve.Stderr = &said, &said
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = serve.Process.Kill()
		_ = serve.Wait()
		if t.Failed() {
			t.Logf("the daemon said:\n%s", said.String())
		}
	})
}

// screen is AutoCode running on a terminal of the test's.
type screen struct {
	*tuicore.TestBackend
	t   *testing.T
	end func() // ends the run, once
}

func onScreen(t *testing.T, dir string) screen {
	t.Helper()
	return onScreenIn(t, dir, tui.RelaunchIn{})
}

// onScreenIn is onScreen after a relaunch into next.
func onScreenIn(t *testing.T, dir string, next tui.RelaunchIn) screen {
	t.Helper()
	o, err := options(dir, false, next)
	if err != nil {
		t.Fatal(err)
	}
	b := tuicore.NewTestBackend(120, 36)
	o.Backend = b
	ctx, cancel := context.WithCancel(context.Background())
	var said bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- app.RunProduct(ctx, o, false, &said) }()
	end := sync.OnceFunc(func() {
		cancel()
		select {
		case code := <-done:
			if code != 0 {
				t.Errorf("ended with %d: %s", code, said.String())
			}
		case <-time.After(30 * time.Second):
			t.Error("it did not end with its context")
		}
	})
	t.Cleanup(end)
	return screen{b, t, end}
}

// firstRun answers Yes, Vim, to the question a first run asks, and waits until the answer is stored: a window
// ended before that asks again the next time. It is under a start page, and over anything else.
func (s screen) firstRun() {
	s.t.Helper()
	s.shows("Do you use Vim?")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyTab}, tuicore.KeyEvent{Code: tuicore.KeyEnter})
	s.lacks("Do you use Vim?")
	exe, err := os.Executable()
	if err != nil {
		s.t.Fatal(err)
	}
	var out []byte
	for end := time.Now().Add(60 * time.Second); !bytes.Contains(out, []byte("tui.editor.keymap")); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("the answer was not stored; the preferences: %s (%v)", out, err)
		}
		out, err = exec.Command(exe, "--call", "preference.list").CombinedOutput() // as the installed autodoc (daemon)
	}
}

// keepsTerminal waits until the daemon has kept that session id has its terminal panel open: what is open is
// looked at every few seconds, and a window that ends before that comes back without it.
func (s screen) keepsTerminal(id string) {
	s.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		s.t.Fatal(err)
	}
	var out []byte
	for end := time.Now().Add(60 * time.Second); !strings.Contains(strings.ReplaceAll(string(out), `\`, ""), `"terminal":true`); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("the terminal was not kept; the session: %s (%v)", out, err)
		}
		out, err = exec.Command(exe, "--call", "session.history", fmt.Sprintf("[%q]", id)).CombinedOutput()
	}
}

func (s screen) keys(ks ...tuicore.KeyEvent) {
	s.t.Helper()
	for _, k := range ks {
		if err := s.Inject(k); err != nil {
			s.t.Fatal(err)
		}
	}
}

func (s screen) types(text string) {
	s.t.Helper()
	for _, r := range text {
		s.keys(tuicore.KeyEvent{Code: r, Text: string(r)})
	}
}

func (s screen) until(what string, ok func(string) bool) {
	s.t.Helper()
	for end := time.Now().Add(60 * time.Second); !ok(s.String()); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("no %s on the screen:\n%s", what, s.String())
		}
	}
}

func (s screen) shows(texts ...string) {
	s.t.Helper()
	for _, x := range texts {
		s.until(x, func(at string) bool { return strings.Contains(at, x) })
	}
}

func (s screen) lacks(x string) {
	s.t.Helper()
	s.until("end of "+x, func(at string) bool { return !strings.Contains(at, x) })
}

func write(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestAProjectOnScreen: the window opens on the project's folder with its tree, the next run on it again, whose top level
// follows the disk, a folder opened under it staying open.
func TestAProjectOnScreen(t *testing.T) {
	home(t)
	daemon(t)
	dir := filepath.Join(t.TempDir(), "myproj")
	write(t, filepath.Join(dir, "sub", "inner.txt"))
	write(t, filepath.Join(dir, "bee.txt"))
	write(t, filepath.Join(dir, ".git", "HEAD"))
	s := onScreen(t, dir)
	s.firstRun()
	s.shows("myproj/", "sub/", "bee.txt")
	s.end()
	s = onScreen(t, "") // the project last opened
	s.shows("myproj/", "sub/", "bee.txt")
	s.lacks("inner.txt")
	s.lacks("AutoCode dev") // About, which would cover the project
	s.lacks("Manage workspaces")
	s.keys(tuicore.KeyEvent{Code: 'h', Mods: tuicore.ModCtrl}, tuicore.KeyEvent{Code: tuicore.KeyDown}, tuicore.KeyEvent{Code: tuicore.KeyEnter})
	s.shows("inner.txt")
	if strings.Contains(s.String(), ".git") {
		t.Errorf(".git is in the tree:\n%s", s.String())
	}
	write(t, filepath.Join(dir, "late.txt"))
	s.shows("late.txt")
	if err := os.Remove(filepath.Join(dir, "bee.txt")); err != nil {
		t.Fatal(err)
	}
	s.lacks("bee.txt")
	s.shows("inner.txt") // the folder opened stays open as the one above it is read again
}

// TestTheStartPage: with no project opened yet the window opens on the start page; a folder typed
// there is the project.
func TestTheStartPage(t *testing.T) {
	home(t)
	daemon(t)
	dir := filepath.Join(t.TempDir(), "typed")
	write(t, filepath.Join(dir, "only.txt"))
	s := onScreen(t, "")
	s.shows("open a project")
	s.types(dir)
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEnter})
	s.firstRun()
	s.shows("typed/", "only.txt")
}

// TestTheWaysIntoAProject, on the screen: a folder that isn't there is made, asked first; the page closed, the place of
// the tree says that there is no project, with the ways into one; and File › New project… makes one.
func TestTheWaysIntoAProject(t *testing.T) {
	home(t)
	daemon(t)
	in := t.TempDir()
	s := onScreen(t, "")
	s.shows("open a project", "Browse…")
	s.types("nowhere")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEnter})
	s.shows("No project you opened before")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyTab})
	s.types("b")
	s.shows("Enter goes into a folder")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEscape})
	s.lacks("Enter goes into a folder")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEscape})
	s.lacks("OPENED BEFORE")
	s.firstRun()
	s.shows("No project is open.", "New project…")
	s.keys(tuicore.KeyEvent{Code: 'f', Mods: tuicore.ModAlt})
	s.shows("Recent files")
	s.types("p")
	s.shows("a new project", "In the folder")
	s.types("typed before")
	s.shows("typed before")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEscape})
	s.lacks("In the folder")
	s.keys(tuicore.KeyEvent{Code: 'f', Mods: tuicore.ModAlt})
	s.shows("Recent files")
	s.types("p") // opened again, nothing of it is left
	s.shows("In the folder")
	s.lacks("typed before")
	s.types("greeter")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyTab}, tuicore.KeyEvent{Code: tuicore.KeyEnd}, tuicore.KeyEvent{Code: 'u', Mods: tuicore.ModCtrl})
	s.types(in)
	s.shows("Creates ")
	write(t, filepath.Join(in, "greeter", "old.txt"))
	tab, accept := tuicore.KeyEvent{Code: tuicore.KeyTab}, tuicore.KeyEvent{Code: tuicore.KeyEnter}
	s.keys(tab, tab, tab, accept) // Browse…, the box for git, Create
	s.shows("is there already", "a new project")
	if err := os.RemoveAll(filepath.Join(in, "greeter")); err != nil {
		t.Fatal(err)
	}
	s.keys(accept) // in the name
	s.shows("greeter/")
	s.lacks("a new project")
	s.keys(tuicore.KeyEvent{Code: ' ', Mods: tuicore.ModCtrl}) // SPC's card, with AutoCode's keys and words
	s.shows("PROJECT", "open a project", "its tree", "notes tree", "choose the KB")
	s.types("P")
	s.shows("OPENED BEFORE")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEscape}, tuicore.KeyEvent{Code: tuicore.KeyF1})
	s.shows("SPC P       open a project")
	s.lacks("No project is open.")
	card := tuicore.KeyEvent{Code: ' ', Mods: tuicore.ModCtrl}
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEscape}, card)
	s.shows("its tree")
	s.types("N")
	s.shows("In the folder")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEscape}, card)
	s.shows("its tree")
	s.types("E") // it was shown
	s.lacks("greeter/")
	if fi, err := os.Stat(filepath.Join(in, "greeter")); err != nil || !fi.IsDir() {
		t.Errorf("the project's folder: %v", err)
	}
}

// TestTheCardFitsTheSmallestScreen: SPC's card, as AutoCode has it, is no wider and no higher than a screen of 80 by 20
// leaves it, in every language; and every key that a catalog says in AutoCode's words is on it.
func TestTheCardFitsTheSmallestScreen(t *testing.T) {
	const rows = 16
	keys := slices.Concat((*start.Page)(nil).Keys(), (*tree.Tree)(nil).Keys())
	home(t)
	daemon(t)
	s := onScreen(t, t.TempDir())
	s.firstRun()
	text := regexp.MustCompile(`(?s)<message id="([^"]+)">.*?<translation>([^<]+)</translation>`)
	for i, lang := range []string{"en", "ko_KR", "ja_JP", "zh_CN", "es", "pt_BR"} { // as Options › Language has them
		b, err := i18n.Files.ReadFile("autocode_" + lang + ".xml")
		if err != nil {
			t.Fatal(err)
		}
		said := map[string]string{}
		for _, m := range text.FindAllStringSubmatch(string(b), -1) {
			said[m[1]] = html.UnescapeString(m[2])
		}
		s.keys(tuicore.KeyEvent{Code: 'o', Mods: tuicore.ModAlt})
		s.types("l")
		s.shows("日本語")
		s.types(strconv.Itoa(i + 1))
		s.lacks("日本語")
		s.keys(tuicore.KeyEvent{Code: ' ', Mods: tuicore.ModCtrl})
		row := "/  " + said["autodoc.key.search_or_spc_again"] // on the card alone
		s.shows(row)
		at := s.String()
		for id, x := range said {
			// AutoDoc knows a program's own keys in English alone, as they are declared: theirs are on the card so
			// until it reads the program's catalogs for them too.
			own := slices.IndexFunc(keys, func(k feature.Key) bool { return id == "autodoc.key."+feature.SlugOf(k.Does) })
			if own >= 0 && strings.Contains(at, "  "+keys[own].Does) {
				continue
			}
			if strings.HasPrefix(id, "autodoc.key.") && !strings.Contains(at, "  "+x) {
				t.Errorf("%s: %s, %q, is not on the card", lang, id, x)
			}
		}
		tree, own := strings.Split(at, "\n"), keys[slices.IndexFunc(keys, func(k feature.Key) bool { return k.Show == "E" })].Does
		first := slices.IndexFunc(tree, func(l string) bool {
			return strings.Contains(l, "E  "+own) || strings.Contains(l, "E  "+said["autodoc.key."+feature.SlugOf(own)])
		})
		if first < 1 || !strings.Contains(tree[first-1], said["autodoc.card.group.agents"]) {
			t.Errorf("%s: no heading %q over the project's keys:\n%s", lang, said["autodoc.card.group.agents"], at)
		}
		if w, h := cardSize(t, at, row); w > feature.CardBodyWidth || h > rows {
			t.Errorf("%s: the card is %d cells by %d rows, and %d by %d is what it has:\n%s", lang, w, h, feature.CardBodyWidth, rows, at)
		}
		s.keys(tuicore.KeyEvent{Code: tuicore.KeyEscape})
		s.lacks(row)
	}
}

// cardSize is the widest line, in cells, and the lines of the dialog on the screen that has row in it:
// from the frame's first line to the rule over its last part, less the empty lines at either end.
func cardSize(t *testing.T, screen, row string) (width, height int) {
	t.Helper()
	lines := strings.Split(screen, "\n")
	on := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, row) })
	inside := func(l string) string { // between the two sides of the frame, the last ones left of the middle and right of it
		mid := len(l) / 2
		for mid > 0 && !utf8.RuneStart(l[mid]) {
			mid--
		}
		from, to := strings.LastIndex(l[:mid], "│"), strings.Index(l[mid:], "│")
		if from < 0 || to < 0 {
			return ""
		}
		return strings.TrimRight(l[from+len("│"):mid+to], " ")
	}
	var body []string
	for i := on; i >= 0 && !strings.Contains(lines[i], "┌ "); i-- {
		body = append([]string{inside(lines[i])}, body...)
	}
	for i := on + 1; i < len(lines) && !strings.Contains(lines[i], "├─"); i++ {
		body = append(body, inside(lines[i]))
	}
	for len(body) > 0 && body[0] == "" {
		body = body[1:]
	}
	for len(body) > 0 && body[len(body)-1] == "" {
		body = body[:len(body)-1]
	}
	if len(body) < 10 {
		t.Fatalf("no card with %q on the screen:\n%s", row, screen)
	}
	left := 1000
	for _, l := range body {
		if l != "" {
			left = min(left, len(l)-len(strings.TrimLeft(l, " ")))
		}
	}
	for _, l := range body {
		width = max(width, tuicore.StringWidth(l)-left)
	}
	return width, len(body)
}

// TestATerminalGoesOnWithoutTheWindow: a program in a terminal outlives the window, and the next one,
// started again into the session, has it back, in the session's project whatever folder the arguments
// name. When that folder is gone, the start page has it. The commands of a terminal find, name, tell and
// end the session with no window.
func TestATerminalGoesOnWithoutTheWindow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the shell's own words, and a folder that a program is in is taken away")
	}
	home(t)
	daemon(t)
	t.Setenv("SHELL", "/bin/sh")
	dir := filepath.Join(t.TempDir(), "greeter")
	write(t, filepath.Join(dir, "bee.txt"))
	s := onScreen(t, dir)
	s.firstRun()
	s.shows("greeter/", "bee.txt")
	s.types(" `")
	s.until("prompt", func(at string) bool { // "$", root's "#", or macOS's "sh-3.2$"
		_, panel, open := strings.Cut(at, "┌ terminal")
		return open && (strings.Contains(panel, "$ ") || strings.Contains(panel, "# "))
	})
	s.types("echo up-$((40+2))")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEnter})
	s.shows("up-42")
	ids := running(t)
	if len(ids) != 1 {
		t.Fatalf("the sessions that run are %v, want one", ids)
	}
	s.keepsTerminal(ids[0])
	s.end()
	if now := running(t); !slices.Equal(now, ids) {
		t.Fatalf("after the window the sessions that run are %v, want %v", now, ids)
	}
	other := t.TempDir()
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{dir: ids[0], other: tui.FreshSession, "": ""} { // a project's own; asked with none named
		if o, err := options(in, false, tui.RelaunchIn{}); err != nil || o.Session != want {
			t.Errorf("in %q the session %q opens (%v), want %q", in, o.Session, err, want)
		}
	}
	next := tui.RelaunchIn{Session: ids[0], Folder: root}
	s = onScreenIn(t, other, next)
	s.shows("greeter/", "bee.txt", "┌ terminal", "up-42") // its panel was open, and is again
	s.end()

	cli := func(args ...string) string {
		t.Helper()
		var out, errs bytes.Buffer
		if code := run(append([]string{"session"}, args...), &out, &errs); code != 0 {
			t.Fatalf("session %q: exit %d: %s", args, code, errs.String())
		}
		return out.String()
	}
	l := ""
	for end := time.Now().Add(60 * time.Second); !strings.Contains(l, ids[0]); time.Sleep(100 * time.Millisecond) { // its process looks for the daemon seldom
		if time.Now().After(end) {
			t.Fatalf("the session is not listed:\n%s", l)
		}
		l = cli("list")
	}
	if !strings.Contains(l, "PROJECT") || !strings.Contains(l, root) {
		t.Errorf("the list:\n%s", l)
	}
	cli("rename", ids[0], "the greeter")
	if h := cli("history", "the greeter"); !strings.Contains(h, ids[0]) || !strings.Contains(h, "terminal started") {
		t.Errorf("the history:\n%s", h)
	}

	if h := cli("history", "the greeter"); strings.Contains(h, "workspace changed") {
		t.Errorf("a session that stayed in its project has moved:\n%s", h)
	}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	// with no folder named and the last project gone, the question comes before the start page
	s = onScreen(t, "")
	s.shows("Open a session", "the greeter")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEscape})
	s.lacks("Open a session")
	s.shows("open a project")
	s.end()
	s = onScreenIn(t, other, next)
	s.shows("OPENED BEFORE", "The folder ", "greeter, where the session was, is gone.")
	s.keys(tuicore.KeyEvent{Code: tuicore.KeyEscape})
	s.lacks("OPENED BEFORE")
	s.types(" `") // the page got the keyboard back, and lies over the panel
	s.shows("up-42")
	s.end()
	if out := cli("end", "the greeter"); !strings.Contains(out, "the greeter has ended") || slices.Contains(running(t), ids[0]) {
		t.Errorf("ended: %q, and %v run", out, running(t))
	}
}
