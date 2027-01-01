package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	autodocconfig "github.com/yongjohnlee80/autodoc/core/config"
	"github.com/yongjohnlee80/autodoc/internal/install"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui"
)

// home gives the run folders of the test's own, and an autodoc that is this test binary.
func home(t *testing.T) string {
	t.Helper()
	tmp := "" // short: a session's socket is in it, and macOS has a long one of its own
	if runtime.GOOS == "darwin" {
		tmp = "/tmp"
	}
	dir, err := os.MkdirTemp(tmp, "ac")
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

// launched has run record what it would launch, in place of a window, as a build that has one.
func launched(t *testing.T) (got *tui.LaunchOptions, window *bool) {
	t.Helper()
	was, had := runProduct, hasWindow
	t.Cleanup(func() { runProduct, hasWindow = was, had })
	hasWindow = true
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

// TestABuildWithoutAWindow: the terminal version runs in the terminal, asked with --tui or not, and says
// there that AutoDoc is missing.
func TestABuildWithoutAWindow(t *testing.T) {
	home(t)
	got, window := launched(t)
	hasWindow = false
	proj := t.TempDir()
	for _, args := range [][]string{{proj}, {"--tui", proj}} {
		*window = true
		var out, errs bytes.Buffer
		if code := run(args, &out, &errs); code != 7 || *window || got.Product.Project() == "" {
			t.Errorf("%q: exit %d, a window %v, on %q: %s", args, code, *window, got.Product.Project(), errs.String())
		}
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv(EnvAutodoc, "")
	var out, errs bytes.Buffer
	if code := run([]string{proj}, &out, &errs); code != 1 || !strings.HasPrefix(errs.String(), "autocode: AutoCode runs on AutoDoc ") {
		t.Errorf("without AutoDoc: exit %d, %q", code, errs.String())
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
		{[]string{"session", "list"}, "no-such-autodoc", 1, "", "$AUTOCODE_AUTODOC names an AutoDoc that can't be run"},
		{nil, "no-such-autodoc", 1, "", "$AUTOCODE_AUTODOC names"},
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
		{tui.RelaunchIn{Session: tui.FreshSession, Folder: its}, its, "", false}, // from a window that had a session, whatever the flag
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

// TestAutodocIsFoundWhereItsInstallerPutIt: the one on the PATH goes before; a start from the desktop's menu
// often has a PATH without it, and then the record's is taken, or the installer's usual place. With none
// anywhere the user is told which is needed, and where to get it.
func TestAutodocIsFoundWhereItsInstallerPutIt(t *testing.T) {
	dir := home(t)
	t.Setenv(EnvAutodoc, "")
	t.Setenv("USERPROFILE", dir)
	t.Setenv("PATH", t.TempDir())
	if _, err := autodocBin(); err == nil || !strings.Contains(err.Error(), "AutoDoc "+needsAutodoc+" or newer") || !strings.Contains(err.Error(), "autodoc/releases") {
		t.Errorf("with none anywhere: %v", err)
	}
	got, window := launched(t)
	var out, errs bytes.Buffer
	if code := run([]string{t.TempDir()}, &out, &errs); code != 7 || !*window || got.Product.Autodoc != usualAutodoc() || !filepath.IsAbs(got.Product.Autodoc) {
		t.Errorf("a window, which is to say it itself: exit %d, %+v: %s", code, got.Product, errs.String())
	}
	if code := run([]string{"--tui", t.TempDir()}, &out, &errs); code != 1 || !strings.HasPrefix(errs.String(), "autocode: AutoCode runs on AutoDoc ") {
		t.Errorf("in a terminal: exit %d, %q", code, errs.String())
	}
	exe, usual := "autodoc", filepath.Join(dir, ".local", "bin")
	if runtime.GOOS == "windows" {
		exe, usual = "autodoc.exe", filepath.Join(dir, "Programs", "AutoDoc")
	}
	put := func(folder string) string {
		t.Helper()
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		at := filepath.Join(folder, exe)
		if err := os.WriteFile(at, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return at
	}
	want := func(what, at string) {
		t.Helper()
		if got, err := autodocBin(); err != nil || got != at {
			t.Errorf("%s: %q, %v; want %q", what, got, err, at)
		}
	}
	want("in the usual place", put(usual))
	recorded := put(filepath.Join(dir, "elsewhere"))
	record, err := install.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, fmt.Appendf(nil, "method = \"script\"\nbin = %q\n", recorded), 0o600); err != nil {
		t.Fatal(err)
	}
	want("where the record says", recorded)
	onPath := put(filepath.Join(dir, "path"))
	t.Setenv("PATH", filepath.Dir(onPath))
	want("on the PATH", onPath)
}
