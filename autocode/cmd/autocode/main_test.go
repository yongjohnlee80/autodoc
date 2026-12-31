package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/tui"
)

// home gives the run folders of the test's own, and an autodoc that is this test binary.
func home(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, v := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "AppData", "LocalAppData"} {
		t.Setenv(v, dir)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvAutodoc, exe)
	return dir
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
		{nil, "no-such-autodoc", 1, "", "github.com/yongjohnlee80/autodoc/releases"},
		{[]string{"--version"}, "no-such-autodoc", 0, "autocode " + version + "\n", ""},
	} {
		if c.autodoc != "" {
			t.Setenv(EnvAutodoc, c.autodoc)
		}
		var out, errs bytes.Buffer
		if code := run(c.args, &out, &errs); code != c.code || out.String() != c.out || !strings.Contains(errs.String(), c.errsay) {
			t.Errorf("%q: exit %d, out %q, err %q; want %d, %q, and %q said", c.args, code, out.String(), errs.String(), c.code, c.out, c.errsay)
		}
	}
}
