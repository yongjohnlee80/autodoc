package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/config"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/internal/proctree"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui"
)

// TestTheSessionCommand: what it takes, and what it refuses before it asks any daemon.
func TestTheSessionCommand(t *testing.T) {
	for _, c := range []struct {
		args   []string
		rest   string
		config string
		ok     bool
	}{
		{[]string{"session", "list", "--all"}, "list --all", "", true},
		{[]string{"--config", "c.toml", "session", "end", "x"}, "end x", "c.toml", true},
		{[]string{"session"}, "", "", true},
		{[]string{"--session-host", "x"}, "", "", false},
		{[]string{"crew", "list"}, "", "", false},
		{nil, "", "", false},
	} {
		rest, config, ok := sessionCommandArgs(c.args)
		if strings.Join(rest, " ") != c.rest || config != c.config && c.ok || ok != c.ok {
			t.Errorf("%q: %q, %q, %v", c.args, rest, config, ok)
		}
	}
	var out, errOut bytes.Buffer
	if code := sessionMain(t.Context(), "", nil, &out, &errOut); code != 0 || !strings.Contains(out.String(), "autodoc session end <session>") {
		t.Errorf("with nothing asked: %d, %q", code, out.String())
	}
	for _, args := range [][]string{{"nonsense"}, {"end"}, {"rename", "x"}, {"list", "x"}, {"list", "--nonsense"}, {"history", "a", "b"}} {
		errOut.Reset()
		if code := sessionMain(t.Context(), "", args, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "usage: autodoc session") {
			t.Errorf("%q: %d, %q", args, code, errOut.String())
		}
	}
}

// TestWhichSessionAWindowOpens: --new is an id of its own each time, and the workspace stays the one
// asked for; --session and --new together are refused; neither is no session, with no daemon asked.
func TestWhichSessionAWindowOpens(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		o, err := sessionFlags{fresh: true}.open(t.Context(), "", "notes")
		if err != nil || o.workspace != "notes" || seen[o.id] || sessionhost.CheckID(o.id) != nil {
			t.Fatalf("--new: %+v, %v", o, err)
		}
		seen[o.id] = true
	}
	unset := "" // the system's default (config.Sessions.OnFor)
	if (config.Sessions{}).On() {
		unset = tui.AskSession
	}
	for text, want := range map[string]string{"": unset, "[sessions]\nenabled = true\n": tui.AskSession, "[sessions]\nenabled = false\n": "", "[sessions\n": ""} {
		conf := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(conf, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if o, err := (sessionFlags{}).open(t.Context(), conf, "notes"); err != nil || o != (opening{id: want, workspace: "notes"}) {
			t.Errorf("neither, with the config %q: %+v, %v", text, o, err)
		}
		// the same file, in its default place and named by nothing
		home := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", home)
		if err := os.MkdirAll(filepath.Join(home, "autodoc"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "autodoc", "config.toml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if o, err := (sessionFlags{}).open(t.Context(), "", "notes"); err != nil || o.id != want {
			t.Errorf("neither, with the default config %q: %+v, %v", text, o, err)
		}
		t.Setenv(tui.EnvSessionHost, "abc")
		if o, err := (sessionFlags{}).open(t.Context(), conf, "notes"); err != nil || o.id != "" {
			t.Errorf("neither, with a session named in the environment: %+v, %v", o, err)
		}
		t.Setenv(tui.EnvSessionHost, "")
	}
	if _, err := (sessionFlags{name: "x", fresh: true}).open(t.Context(), "", ""); err == nil || !strings.Contains(err.Error(), "one of them") {
		t.Errorf("both: %v", err)
	}
}

// TestARelaunchOpensWhateverBecameOfItsSession: with no daemon to ask, one whose process answers is gone
// back to, by its id; one that doesn't answer is opened anew, with its files; and so is one that was over.
func TestARelaunchOpensWhateverBecameOfItsSession(t *testing.T) {
	dir, err := os.MkdirTemp("", "ac") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	conf := filepath.Join(dir, "config.toml")
	text := fmt.Sprintf("[server]\nstate_dir = %q\ndata_dir = %q\nsocket = %q\n", dir, dir, filepath.Join(dir, "no", "d.sock"))
	if err := os.WriteFile(conf, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sessionhost.Folder(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(ipc.AddrIn(sessionhost.Folder(dir), "abc.sock"), nil)
	if err != nil {
		t.Fatal(err)
	}
	h := sessionhost.New(sessionhost.Options{Session: "abc", Product: "autodoc"})
	over := make(chan struct{})
	go func() { _ = h.Serve(ln); close(over) }()
	was := sessionWorkspace
	defer func() { sessionWorkspace = was }()
	known, lost := "", ""
	sessionWorkspace = func(context.Context, string, string) (string, string) { return known, lost }
	open := func(next string) opening {
		o, err := sessionFlags{next: next, fresh: true, name: "x"}.open(t.Context(), conf, "arguments")
		if err != nil {
			t.Fatalf("%s: %v", next, err)
		}
		return o
	}
	if o := open("abc"); o != (opening{id: "abc"}) {
		t.Errorf("one that runs, its workspace unknown: %+v", o)
	}
	known = "kb"
	if o := open("abc"); o != (opening{id: "abc", workspace: "kb"}) {
		t.Errorf("one that runs: %+v", o)
	}
	known, lost = "", "kb"
	if o := open("abc"); o != (opening{id: "abc", gone: "kb"}) {
		t.Errorf("one whose workspace is gone: %+v", o)
	}
	if o := open("gone"); o.from != "gone" || !o.instead || o.id == "gone" || sessionhost.CheckID(o.id) != nil {
		t.Errorf("one that is gone: %+v", o)
	}
	if o := open("again:gone"); o.from != "gone" || o.instead || !o.agents || o.id == "" {
		t.Errorf("one that was over: %+v", o)
	}
	if err := sessionhost.End(t.Context(), dir, "abc"); err != nil {
		t.Fatal(err)
	}
	<-over
}

// TestARelaunchNamesItsSession: the program that takes this one's place is told the session, whatever
// its arguments say.
func TestARelaunchNamesItsSession(t *testing.T) {
	was := execProgram
	defer func() { execProgram = was }()
	var got []string
	execProgram = func(_ string, _, env []string, _ func(proctree.Ended)) error {
		got = env
		return errors.New("not replaced")
	}
	_ = afterRun(errors.Join(tui.RelaunchIn{Session: "abc"}, errors.New("another")), t.TempDir())
	if !slices.Contains(got, tui.EnvSessionNext+"=abc") {
		t.Error("the session isn't named")
	}
	for _, in := range []tui.RelaunchIn{{Session: "abc"}, {From: "abc"}, {From: "abc", Agents: true}, {Session: "abc", Folder: "/a b/c"}, {From: "abc", Folder: "/c"}} {
		if back := tui.ReadNext(in.Next()); back != in {
			t.Errorf("%+v is read back as %+v", in, back)
		}
	}
	_ = afterRun(tui.ErrRelaunch, t.TempDir())
	if slices.ContainsFunc(got, func(v string) bool { return strings.HasPrefix(v, tui.EnvSessionNext+"=") }) {
		t.Error("a session is named that nobody chose")
	}
}
