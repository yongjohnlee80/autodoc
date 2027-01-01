package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	autodocconfig "github.com/yongjohnlee80/autodoc/core/config"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui"
)

// home gives the run folders of the test's own, and an autodoc that is this test binary.
func home(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ac") // short: a session's socket is in it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for _, v := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "AppData", "LocalAppData"} {
		t.Setenv(v, dir)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvAutodoc, exe)
	t.Cleanup(func() { // before the folder goes
		for _, id := range running(t) {
			if err := sessionhost.End(context.Background(), stateDir(t), id); err != nil {
				t.Errorf("the session %s did not end: %v", id, err)
			}
		}
	})
	return dir
}

func stateDir(t *testing.T) string {
	t.Helper()
	_, state, err := folders()
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// running are the ids of the sessions whose process answers.
func running(t *testing.T) (ids []string) {
	t.Helper()
	logs, err := filepath.Glob(filepath.Join(sessionhost.Folder(stateDir(t)), "*.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range logs {
		if id := strings.TrimSuffix(filepath.Base(l), ".log"); sessionhost.Runs(context.Background(), stateDir(t), id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// launched has run record what it would launch, in place of a window.
func launched(t *testing.T) (got *tui.LaunchOptions, window *bool) {
	t.Helper()
	was := runProduct
	t.Cleanup(func() { runProduct = was })
	got, window = &tui.LaunchOptions{}, new(bool)
	runProduct = func(_ context.Context, o tui.LaunchOptions, w bool, _ io.Writer) int {
		*got, *window = o, w
		return 7
	}
	return got, window
}

// TestARunIsAWindowOverAProject: a folder named is the project, its record kept in AutoCode's own
// folder; with none, the one last opened is. A window is the default, --tui the terminal, and the
// exit code is the run's. What the window tells of the KB reaches the record.
func TestARunIsAWindowOverAProject(t *testing.T) {
	dir := home(t)
	proj, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got, window := launched(t)
	var out, errs bytes.Buffer
	if code := run([]string{proj}, &out, &errs); code != 7 || !*window {
		t.Fatalf("exit %d, a window %v: %s", code, *window, errs.String())
	}
	if got.NoSession == (autodocconfig.Sessions{}).On() {
		t.Error("a session is opened where AutoDoc opens none by default, or the other way round")
	}
	p := got.Product
	if p.Name != "autocode" || p.Title != "AutoCode" || !filepath.IsAbs(p.Autodoc) || p.Project() != proj || p.KB() != "" {
		t.Errorf("launched %+v, in %q on %q", p, p.Project(), p.KB())
	}
	for what, d := range map[string]string{"ConfigDir": p.ConfigDir, "StateDir": p.StateDir} {
		if !strings.HasPrefix(d, dir) || filepath.Base(d) != "autocode" {
			t.Errorf("%s is %q, want a folder of AutoCode's own under %q", what, d, dir)
		}
	}
	if err := p.KBChosen("notes"); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"--tui"}, &out, &errs); code != 7 || *window {
		t.Fatalf("--tui: exit %d, a window %v: %s", code, *window, errs.String())
	}
	if p := got.Product; p.Project() != proj || p.KB() != "notes" {
		t.Errorf("the project last opened is %q on %q, want %q on notes", p.Project(), p.KB(), proj)
	}
}

// TestWhatStopsARun: arguments it does not take exit 2; a folder that is not there, and no AutoDoc,
// exit 1, the last with where to get it. --version needs none.
func TestWhatStopsARun(t *testing.T) {
	home(t)
	launched(t)
	for _, c := range []struct {
		args        []string
		autodoc     string
		code        int
		out, errsay string
	}{
		{[]string{"a", "b"}, "", 2, "", "one folder at a time"},
		{[]string{"--serve"}, "", 2, "", "usage: autocode"},
		{[]string{"-h"}, "", 0, "", "usage: autocode"},
		{[]string{filepath.Join(t.TempDir(), "gone")}, "", 1, "", "autocode:"},
		{[]string{"session", "no-such"}, "", 2, "", "usage: autocode session <command>"},
		{[]string{"session", "help"}, "", 0, "", ""},
		{[]string{tui.SessionHostFlag, "x"}, "no-such-autodoc", 2, "", tui.SessionHostFlag + " is how autocode starts"},
		{[]string{"session", "list"}, "no-such-autodoc", 1, "", "github.com/yongjohnlee80/autodoc/releases"},
		{nil, "no-such-autodoc", 1, "", "github.com/yongjohnlee80/autodoc/releases"},
		{[]string{"--version"}, "no-such-autodoc", 0, "autocode " + version + "\n", ""},
	} {
		if c.autodoc != "" {
			t.Setenv(EnvAutodoc, c.autodoc)
		}
		var out, errs bytes.Buffer
		if code := run(c.args, &out, &errs); code != c.code || c.out != "" && out.String() != c.out || !strings.Contains(errs.String(), c.errsay) {
			t.Errorf("%q: exit %d, out %q, err %q; want %d, %q, and %q said", c.args, code, out.String(), errs.String(), c.code, c.out, c.errsay)
		}
	}
}

// TestAStartAgainGoesToItsSession: the session and the folder that a window is started again with go over
// the arguments, --no-session among them; a folder that is gone opens no project, and is named. It is
// said once: the next start goes by its arguments.
func TestAStartAgainGoesToItsSession(t *testing.T) {
	home(t)
	folder := func() string {
		d, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	named, its := folder(), folder()
	gone := filepath.Join(named, "gone")
	const env = "AUTOCODE_SESSION_NEXT"
	got, _ := launched(t)
	for _, c := range []struct {
		next          tui.RelaunchIn
		project, gone string
		none          bool
	}{
		{tui.RelaunchIn{Session: "abc", Folder: its}, its, "", false},
		{tui.RelaunchIn{From: "abc", Folder: its}, its, "", false},
		{tui.RelaunchIn{Session: "abc", Folder: gone}, "", gone, false},
		{tui.RelaunchIn{Session: "abc"}, named, "", false},
		{tui.RelaunchIn{Folder: its}, its, "", true},
		{tui.RelaunchIn{}, named, "", true},
	} {
		if s := c.next.Next(); s != "" {
			t.Setenv(env, s)
		}
		var out, errs bytes.Buffer
		if code := run([]string{"--no-session", named}, &out, &errs); code != 7 {
			t.Fatalf("%+v: exit %d: %s", c.next, code, errs.String())
		}
		session := c.next.Session
		if session == "" && c.next.From == "" {
			session = tui.FreshSession // the folder is named
		}
		if got.Session != session || got.SessionFrom != c.next.From || got.Product.Project() != c.project || got.FolderGone != c.gone || got.NoSession != c.none {
			t.Errorf("%+v: session %q from %q, in %q, gone %q, none %v", c.next, got.Session, got.SessionFrom, got.Product.Project(), got.FolderGone, got.NoSession)
		}
		if s, ok := os.LookupEnv(env); ok {
			t.Errorf("%s is still %q", env, s)
		}
	}
}

// TestTheAutodocThatIsNeeded: a protocol that is raised raises the release the user is told to install.
func TestTheAutodocThatIsNeeded(t *testing.T) {
	if was := int64(60); rpc.Protocol != was {
		t.Errorf("AutoDoc speaks protocol %d now: needsAutodoc, %s, is to be its first release, and this test its number", rpc.Protocol, needsAutodoc)
	}
}
