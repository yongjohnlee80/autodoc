package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yongjohnlee80/autodoc/internal/install"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/tui/system"
)

// scriptInstall is a record install-autodoc.sh wrote, its update.sh at update.
func scriptInstall(update string) func() (install.Record, bool, error) {
	return func() (install.Record, bool, error) {
		return install.Record{Method: "script", Version: "v9.9.8", Bin: "/u/.local/bin/autodoc", Update: update}, true, nil
	}
}

// updateScript writes the update script this OS's install runs (install.Record.UpdateCommand), which
// says it ran and exits code: update.sh, run by /bin/sh; on Windows update.ps1, run by PowerShell.
func updateScript(t *testing.T, code string) string {
	t.Helper()
	if filepath.Separator == '\\' {
		p := filepath.Join(t.TempDir(), "update.ps1")
		if err := os.WriteFile(p, []byte("Write-Output (\"update-sh-\" + (40 + 2))\nexit "+code+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := filepath.Join(t.TempDir(), "update.sh")
	if err := os.WriteFile(p, []byte("echo update-sh-$((40+2))\nexit "+code+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestAboutOffersUpdateOnlyForAScriptInstall: About's Update shows when install-autodoc.sh's record
// says it installed this AutoDoc, this very binary; with no record, another method's, one that
// doesn't read, or a record whose binary is another file than the one running (a build from
// source, a release candidate), About shows Close alone: Update would update the installed binary,
// and the restart would bring this one back, still asking.
func TestAboutOffersUpdateOnlyForAScriptInstall(t *testing.T) {
	t.Parallel()
	notes := map[string][]string{"kb": {"a.md", "a\n"}}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "autodoc")
	if err := os.WriteFile(other, []byte("another build\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	installedAt := func(bin string) func() (install.Record, bool, error) {
		return func() (install.Record, bool, error) {
			return install.Record{Method: "script", Version: "v9.9.8", Bin: bin, Update: "/u.sh"}, true, nil
		}
	}
	type row struct {
		name   string
		record func() (install.Record, bool, error)
		want   bool
	}
	rows := []row{
		{"a script install", scriptInstall("/u/.local/state/autodoc/update.sh"), true},
		{"the installed binary itself", installedAt(self), true},
		{"another build than the installed one", installedAt(other), false},
	}
	if link := filepath.Join(t.TempDir(), "autodoc"); os.Symlink(self, link) == nil {
		rows = append(rows, row{"a link to the installed binary", installedAt(link), true})
	}
	for _, tc := range append(rows, []row{
		{"no record", func() (install.Record, bool, error) { return install.Record{}, false, nil }, false},
		{"brew's", func() (install.Record, bool, error) {
			return install.Record{Method: "brew", Update: "/u.sh"}, true, nil
		}, false},
		{"a record that doesn't read", func() (install.Record, bool, error) {
			return install.Record{}, false, errors.New("install: bad toml")
		}, false},
	}...) {
		t.Run(tc.name, func(t *testing.T) {
			d := startDaemon(t, notes)
			r := runTUI(t, NewSession(d.sock, nil), Options{InstallRecord: tc.record})
			r.connected(t)
			r.h.p.Post(func() { r.h.open("about") })
			r.s.WaitForText(t, "about autodoc")
			r.s.WaitForText(t, "Close")
			if got := strings.Contains(r.s.String(), "Update"); got != tc.want {
				t.Fatalf("Update shown %v, want %v:\n%s", got, tc.want, r.s.String())
			}
		})
	}
}

// TestUpdateRunsUpdateShAndOffersTheRestart: Update runs the record's update.sh in a tab of the
// terminal panel; when it ends well and the binary at this one's path is newer, AutoDoc asks to
// restart, naming both versions. A failed update.sh says its code, and offers nothing.
func TestUpdateRunsUpdateShAndOffersTheRestart(t *testing.T) {
	t.Parallel()
	disarm(t)
	tuneEnv(t, "SHELL=/bin/sh", "HOME="+t.TempDir(), "PS1=$ ")
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	r := runTUI(t, NewSession(d.sock, nil), Options{
		InstallRecord: scriptInstall(updateScript(t, "0")),
		AboutInfo:     AboutInfo{Version: "v9.9.8"},
		Installed:     func() (string, error) { return "v9.9.9", nil },
	})
	r.connected(t)
	r.h.p.Post(r.h.updateAutoDoc)
	// the script's own words, once its program has started: a start's bound, not a frame's
	r.waitWithin(t, "the script's output", shellStartWait, func() bool { return strings.Contains(r.s.String(), "update-sh-42") })
	r.s.WaitForText(t, "restart AutoDoc?")
	r.s.WaitForText(t, "AutoDoc v9.9.9 is installed (this is v9.9.8)")

	script := updateScript(t, "3")
	failed := runTUI(t, NewSession(d.sock, nil), Options{
		InstallRecord: scriptInstall(script),
		AboutInfo:     AboutInfo{Version: "v9.9.8"},
		Installed:     func() (string, error) { return "v9.9.9", nil },
	})
	failed.connected(t)
	failed.h.p.Post(failed.h.updateAutoDoc)
	failed.waitNotice(t, "Update: "+filepath.Base(script)+" exited 3; its tab in the terminal panel says why")
	if strings.Contains(failed.s.String(), "restart AutoDoc?") {
		t.Fatal("a failed update offered the restart")
	}
}

// A failed update names the script that failed: update.ps1 on Windows, which this Linux cell stands
// in for by telling the exit handler its name.
func TestAFailedUpdateNamesItsOwnScript(t *testing.T) {
	disarm(t)
	tuneEnv(t, "SHELL=/bin/sh", "HOME="+t.TempDir(), "PS1=$ ")
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	r := runTUI(t, NewSession(d.sock, nil), Options{InstallRecord: scriptInstall("/u/update.ps1")})
	r.connected(t)
	r.h.p.Post(func() { r.h.updateExited("update.ps1", 3) })
	r.waitNotice(t, "Update: update.ps1 exited 3; its tab in the terminal panel says why")
}

// TestAnUpdateThatChangedNothingSaysSo: update.sh ended well, but the binary at this one's path is
// the version running: no restart is offered.
func TestAnUpdateThatChangedNothingSaysSo(t *testing.T) {
	t.Parallel()
	disarm(t)
	tuneEnv(t, "SHELL=/bin/sh", "HOME="+t.TempDir())
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	r := runTUI(t, NewSession(d.sock, nil), Options{
		InstallRecord: scriptInstall(updateScript(t, "0")),
		AboutInfo:     AboutInfo{Version: "v9.9.8"},
		Installed:     func() (string, error) { return "v9.9.8", nil },
	})
	r.connected(t)
	r.h.p.Post(r.h.updateAutoDoc)
	r.waitNotice(t, "Update: AutoDoc is up to date (v9.9.8)")
	if strings.Contains(r.s.String(), "restart AutoDoc?") {
		t.Fatal("an update that changed nothing offered the restart")
	}
}

// TestRestartNowWithNoBackendOfItsOwnRelaunchesTheUI: a program that starts no daemon has none to
// restart: Restart now quits it to relaunch (Run returns ErrRelaunch).
func TestRestartNowWithNoBackendOfItsOwnRelaunchesTheUI(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	r := runTUI(t, NewSession(d.sock, nil), Options{InstallRecord: scriptInstall("/u.sh")})
	r.connected(t)
	r.h.p.Post(func() { r.h.restartUpdated(r.h.connectedTarget()) })
	// the relaunch quits the loop: the flag is read off it
	r.waitWithin(t, "the quit to relaunch", daemonWait, r.h.relaunching.Load)
}

// TestRestartNowRestartsTheBackendThenRelaunches: with a backend of its own, Restart now restarts it
// as Restart backend… does, and once the installed one answers, the UI quits to relaunch.
func TestRestartNowRestartsTheBackendThenRelaunches(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "upd")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := ipc.ScratchAddr(dir, "s.sock")
	notes := map[string][]string{"kb": {"a.md", "a\n"}}
	old := startDaemonWith(t, sock, notes, daemonOpts{version: "v1"})
	var spawns atomic.Int32
	sess := NewSession(sock, func() (string, error) {
		if spawns.Add(1) > 1 {
			return "", errors.New("spawned already")
		}
		startDaemonWith(t, sock, notes, daemonOpts{version: "v2"})
		return "", nil
	})
	r := runTUI(t, sess, Options{InstallRecord: scriptInstall("/u.sh"), Installed: func() (string, error) { return "v2", nil }})
	r.ready(t)
	onLoop(r, func() bool {
		r.h.awaitExit = func(ctx context.Context, _ int64) bool {
			select {
			case <-old.stopped:
				return true
			case <-ctx.Done():
				return false
			}
		}
		return true
	})
	if r.h.relaunching.Load() {
		t.Fatal("relaunching before Restart now")
	}
	r.h.p.Post(func() { r.h.restartUpdated(r.h.connectedTarget()) })
	r.s.WaitForText(t, "backend restarted: autodoc v1 → v2")
	// the relaunch quits the loop: the flag is read off it
	r.waitWithin(t, "the quit to relaunch", daemonWait, r.h.relaunching.Load)
	// the program has quit: the session is read directly, not on the loop
	if v := r.h.session.Version(); v != "v2" {
		t.Errorf("relaunched against %q, want the installed v2", v)
	}
}

// TestHowToUpdateIsAboutsUpdateForAScriptInstall: a newer release's word says About › Update when
// install-autodoc.sh installed this AutoDoc, whatever its path.
func TestHowToUpdateIsAboutsUpdateForAScriptInstall(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	r := attached(t, d)
	s := startupOf(r)
	got := onLoop(r, func() string {
		s.Exe = func() (string, error) { return "/home/u/.local/bin/autodoc", nil }
		s.Scripted = func() bool { return true }
		return s.How(system.Release{Tag: "v0.1.38", URL: "https://example/r"})
	})
	if got != "About › Update" {
		t.Fatalf("how %q, want About › Update", got)
	}
}
