package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// ANOTHER PROGRAM ON THE INSTALLED AUTODOC'S DAEMON. The program is the stand-in of
// productgrants_test.go, its installed autodoc installed_test.go's: each cell scripts what that
// binary answers, and plays the daemons itself.

// productRig is a program with a scripted installed autodoc.
type productRig struct {
	p   *Product
	dir string // the installed autodoc's script
}

// newProductRig is one whose installed autodoc is version v and serves this build's protocol.
func newProductRig(t *testing.T, v string) *productRig {
	t.Helper()
	inst, dir := scriptedAutodoc(t, "", nil)
	g := &productRig{p: standInProduct(t), dir: dir}
	g.p.Autodoc, g.p.env = inst.bin, inst.env
	g.says(t, "stdout--version", "autodoc "+v+"\n")
	g.serves(t, rpc.MinProtocol, rpc.Protocol)
	return g
}

// says writes one file of the script. It is renamed into place, so a run never reads half of it.
func (g *productRig) says(t *testing.T, name, text string) {
	t.Helper()
	part := filepath.Join(t.TempDir(), "part")
	if err := os.WriteFile(part, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(part, filepath.Join(g.dir, name)); err != nil {
		t.Fatal(err)
	}
}

func (g *productRig) serves(t *testing.T, oldest, newest int64) {
	t.Helper()
	g.says(t, "stdout--contracts", fmt.Sprintf(`{"min_protocol":%d,"protocol":%d}`, oldest, newest))
}

// finds has the installed autodoc name the daemon on sock, as its hello describes it.
func (g *productRig) finds(t *testing.T, sock string) rpc.ProbeInfo {
	t.Helper()
	info, err := rpc.Probe(context.Background(), ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	g.names(t, printedDaemon{Address: sock, StoreID: info.StoreID, Engine: info.Engine, Schema: info.Schema, Instance: info.Instance})
	return info
}

// names has the installed autodoc name d.
func (g *productRig) names(t *testing.T, d printedDaemon) {
	t.Helper()
	line, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	g.says(t, "stdout--ensure", string(line))
	g.says(t, "stdout--restart", string(line))
}

// restarts are the runs that asked for a restart.
func (g *productRig) restarts(t *testing.T) [][]string {
	t.Helper()
	return slices.DeleteFunc(ranWith(t, g.dir), func(argv []string) bool { return !slices.Contains(argv, "--restart") })
}

func (g *productRig) run(t *testing.T) *running {
	t.Helper()
	return runTUI(t, productSession(g.p), productOptions(Options{}, g.p))
}

// refused waits for the mismatch dialog, and answers what it says and whether it offers a restart.
func (r *running) refused(t *testing.T) (string, bool) {
	t.Helper()
	r.waitWithin(t, "the mismatch dialog", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.mismatchOpen && !r.h.connecting }) })
	return r.source("App.mismatchQuestion"), r.source("App.canRestartMismatch") == "true"
}

func restartRun(instance string) []string {
	return []string{"--print-daemon", "--restart", "--instance", instance, "--serves", strconv.FormatInt(rpc.Protocol, 10)}
}

// TestAboutTellsOfARunMadeAgain: a connect whose run of the installed autodoc was cut off and made once
// more goes well, and About, in either of its two forms, says that it was; of any other it says nothing.
func TestAboutTellsOfARunMadeAgain(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	for _, cut := range []bool{false, true} {
		g := newProductRig(t, "v2")
		g.finds(t, d.sock)
		want := ""
		if cut {
			g.says(t, "cutoff", "")
			want = "AutoDoc ended without a word and was run again (times: 1, the last at "
		}
		r := g.run(t)
		r.waitConnected(t)
		for _, source := range []string{"App.aboutText", "App.aboutError"} {
			if got := r.source(source); strings.Contains(got, "without a word") != cut || !strings.Contains(got, want) {
				t.Errorf("with a run cut off %v, %s is %q", cut, source, got)
			}
		}
	}
}

// TestAProductsRestartIsTheInstalledAutodocs: a daemon older than the program's protocol refuses it.
// The dialog names what is needed, what runs and what is installed. Not Now leaves the daemon
// running and the window open. System › Restart backend… asks again, and Yes has the installed
// autodoc restart that run and no other: this program sends the daemon no shutdown itself. The
// window is then on the daemon that serves.
func TestAProductsRestartIsTheInstalledAutodocs(t *testing.T) {
	t.Parallel()
	sock := restartSock(t)
	old := otherDaemonAs(t, sock, rpc.Protocol-1, "run-old")
	g := newProductRig(t, "v2")
	g.names(t, printedDaemon{Address: sock, Instance: "run-old"})
	r := g.run(t)
	said, offered := r.refused(t)
	for _, want := range []string{"Stand-in needs AutoDoc protocol", fmt.Sprintf("autodoc v-p%d", rpc.Protocol-1), "autodoc v2", "Save your work first"} {
		if !strings.Contains(said, want) {
			t.Errorf("the dialog says %q, without %q", said, want)
		}
	}
	if !offered {
		t.Fatal("no restart is offered, though the installed autodoc serves this protocol")
	}
	r.s.WaitFor(t, "the dialog's answers", func(sc string) bool {
		return strings.Contains(sc, "Not Now") && strings.Contains(sc, "Retry") && strings.Contains(sc, "Restart Now") && !strings.Contains(sc, "Quit")
	})
	r.keys(t, esc())
	r.waitWithin(t, "Not Now", daemonWait, func() bool { return onLoop(r, func() bool { return !r.h.mismatchOpen }) })
	if n := len(g.restarts(t)); n != 0 {
		t.Fatalf("Not Now ran %d restarts", n)
	}
	r.h.p.Post(r.h.startRestart)
	r.s.WaitFor(t, "the question", func(sc string) bool { return strings.Contains(flat(sc), "starts again as autodoc v2") })
	g.says(t, "wait--restart", "") // until this cell has done what the installed autodoc would
	r.keys(t, key('y'))
	r.waitWithin(t, "the installed autodoc's restart", daemonWait, func() bool { return len(g.restarts(t)) == 1 })
	if n := old.shutdowns.Load(); n != 0 {
		t.Errorf("the program sent the daemon %d shutdowns itself", n)
	}
	old.end()
	startDaemonWith(t, sock, map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{version: "v2"})
	g.finds(t, sock)
	g.says(t, "go--restart", "")
	r.s.WaitForText(t, fmt.Sprintf("backend restarted: autodoc v-p%d → v2", rpc.Protocol-1))
	if got := g.restarts(t); len(got) != 1 || !slices.Equal(got[0], restartRun("run-old")) {
		t.Errorf("the installed autodoc was run with %q, want one restart of the run shown", got)
	}
}

// TestAProductIsOfferedNoRestartThatWouldNotHelp: the daemon is left running, and the dialog says
// what to update, when the installed autodoc serves this protocol no more than the running one,
// when its range cannot be read, when the daemon names no run, and when the daemon is the newer.
// Retry looks for the daemon again: by then one that serves runs.
func TestAProductIsOfferedNoRestartThatWouldNotHelp(t *testing.T) {
	for _, c := range []struct {
		name, instance string
		proto          int64
		script         func(t *testing.T, g *productRig)
		says           string
		needs          string
	}{
		{"the installed one is as old", "run-old", rpc.Protocol - 1, func(t *testing.T, g *productRig) { g.serves(t, rpc.MinProtocol, rpc.Protocol-1) }, "the installed autodoc v2 does not serve it either", ""},
		{"the program says what it needs", "run-old", rpc.Protocol - 1, func(t *testing.T, g *productRig) { g.serves(t, rpc.MinProtocol, rpc.Protocol-1) }, "needs AutoDoc v9 or newer, and v2 is installed here", "v9"},
		{"and its daemon names no run", "", rpc.Protocol - 1, func(t *testing.T, g *productRig) { g.serves(t, rpc.MinProtocol, rpc.Protocol-1) }, "needs AutoDoc v9 or newer, and v2 is installed here", "v9"},
		{"what is installed cannot be read", "run-old", rpc.Protocol - 1, func(t *testing.T, g *productRig) { g.says(t, "exit--contracts", "1"); g.says(t, "exit--version", "1") }, "the one installed here didn't say what it is. If it is older", "v9"},
		{"its range cannot be read", "run-old", rpc.Protocol - 1, func(t *testing.T, g *productRig) { g.says(t, "exit--contracts", "1") }, "the installed autodoc v2 does not serve it either", ""},
		{"the daemon names no run", "", rpc.Protocol - 1, nil, "does not say which run it is", ""},
		{"the daemon is newer", "run-new", rpc.Protocol + 1, nil, "Update this program", "v9"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			sock := restartSock(t)
			d := otherDaemonAs(t, sock, c.proto, c.instance)
			g := newProductRig(t, "v2")
			if c.script != nil {
				c.script(t, g)
			}
			g.names(t, printedDaemon{Address: sock, Instance: c.instance})
			g.p.Needs = c.needs
			r := g.run(t)
			said, offered := r.refused(t)
			if offered || !strings.Contains(said, c.says) {
				t.Errorf("a restart offered: %v; the dialog says %q, want %q in it", offered, said, c.says)
			}
			onLoop(r, func() bool { r.h.restartMismatch(); return true }) // one that reaches the host all the same
			d.end()
			startDaemonWith(t, sock, map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{version: "v-new"})
			g.finds(t, sock)
			r.h.p.Post(r.h.retryMismatch)
			r.waitWithin(t, "the daemon that serves", daemonWait, func() bool {
				return onLoop(r, func() bool { return r.h.connected && !r.h.mismatchOpen })
			})
			if n := d.shutdowns.Load(); n != 0 || len(g.restarts(t)) != 0 {
				t.Errorf("%d shutdowns sent and %q run, want the daemon left alone", n, g.restarts(t))
			}
		})
	}
}

// TestAProductsRestartThatStopsNothing: another run holds the store by now, or the installed build
// was replaced by one that does not serve this program. Nothing was stopped, the user is told, and
// the window asks for the daemon again: what it finds is said in its own turn, a restart offered
// again when there is one to offer.
func TestAProductsRestartThatStopsNothing(t *testing.T) {
	for _, c := range []struct {
		name, exit, told string
		offered          bool
	}{
		{"another run", strconv.Itoa(exitInstanceChanged), "the backend is another by now, so nothing was stopped", true},
		{"a build that does not serve", strconv.Itoa(exitCannotServe), "does not serve this program's protocol", false},
		{"a start that failed", "1", "the new one did not start", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			sock := restartSock(t)
			d := otherDaemonAs(t, sock, rpc.Protocol-1, "run-old")
			g := newProductRig(t, "v2")
			g.names(t, printedDaemon{Address: sock, Instance: "run-old"})
			g.says(t, "exit--restart", c.exit)
			g.says(t, "stderr--restart", "the new one did not start\n")
			r := g.run(t)
			if _, offered := r.refused(t); !offered {
				t.Fatal("no restart offered at first")
			}
			if !c.offered {
				g.serves(t, rpc.MinProtocol, rpc.Protocol-1) // replaced while the dialog was open
			}
			r.h.p.Post(r.h.restartMismatch)
			r.waitKept(t, c.told)
			if _, offered := r.refused(t); offered != c.offered {
				t.Errorf("a restart offered afterwards: %v, want %v", offered, c.offered)
			}
			if n := d.shutdowns.Load(); n != 0 || len(g.restarts(t)) != 1 {
				t.Errorf("%d shutdowns sent and %q run, want one restart that stopped nothing", n, g.restarts(t))
			}
		})
	}
}

// TestAProductRestartsTheBackendItIsOn: System › Restart backend… of the connected daemon names the
// version installed now and that run. The window reconnects to the daemon that took its place, told
// to it by the installed autodoc, at another address here.
func TestAProductRestartsTheBackendItIsOn(t *testing.T) {
	t.Parallel()
	notes := map[string][]string{"kb": {"a.md", "a\n"}}
	first, second := restartSock(t), restartSock(t)
	a := startDaemonWith(t, first, notes, daemonOpts{version: "v1"})
	g := newProductRig(t, "v2")
	was := g.finds(t, first)
	r := g.run(t)
	r.ready(t)
	r.h.p.Post(r.h.startRestart)
	r.s.WaitFor(t, "the question", func(sc string) bool {
		return strings.Contains(flat(sc), "Restart the backend (autodoc v1)?") && strings.Contains(flat(sc), "as autodoc v2")
	})
	g.says(t, "wait--restart", "")
	r.keys(t, key('y'))
	r.waitWithin(t, "the installed autodoc's restart", daemonWait, func() bool { return len(g.restarts(t)) == 1 })
	startDaemonWith(t, second, notes, daemonOpts{version: "v2"})
	g.finds(t, second)
	a.stop()
	g.says(t, "go--restart", "")
	r.waitWithin(t, "the daemon that took its place", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.connected && r.h.session.Version() == "v2" })
	})
	if got := g.restarts(t); !slices.Equal(got[0], restartRun(was.Instance)) {
		t.Errorf("the installed autodoc was run with %q, want a restart of the run the window was on", got)
	}
	if got := r.source("App.aboutSocket"); got != second {
		t.Errorf("About names the daemon at %q, want %q", got, second)
	}
}

// kept is whether a notification that holds text was given.
func (r *running) kept(text string) bool {
	return onLoop(r, func() bool {
		return slices.ContainsFunc(r.h.noticeLog.Items, func(n feature.Notice) bool { return strings.Contains(n.Text, text) })
	})
}

// TestARestartIsToldOfOnlyOnceItWasMade: while the installed autodoc is at a restart the window's
// connection ends, and the reconnect finds the same run, still serving. No restart is told of then,
// nor once the installed autodoc says that it refused. One that was made is told of when the window
// is on the run it brought up, though it was on that run before the answer came.
func TestARestartIsToldOfOnlyOnceItWasMade(t *testing.T) {
	for _, made := range []bool{false, true} {
		t.Run(map[bool]string{false: "refused", true: "made"}[made], func(t *testing.T) {
			t.Parallel()
			notes := map[string][]string{"kb": {"a.md", "a\n"}}
			sock, next := restartSock(t), restartSock(t)
			a := startDaemonWith(t, sock, notes, daemonOpts{version: "v1"})
			g := newProductRig(t, "v2")
			g.finds(t, sock)
			r := g.run(t)
			r.ready(t)
			g.says(t, "wait--restart", "")
			onLoop(r, func() bool { r.h.restartConfirmed(r.h.connectedTarget()); return true })
			r.waitWithin(t, "the installed autodoc's restart", daemonWait, func() bool { return len(g.restarts(t)) == 1 })
			gen, serves := onLoop(r, func() uint64 { return r.h.session.Gen() }), "v1"
			if made {
				startDaemonWith(t, next, notes, daemonOpts{version: "v2"})
				g.finds(t, next)
				a.stop() // its end is the watch's to see
				serves = "v2"
			} else {
				onLoop(r, func() bool { r.h.session.Close(); r.h.start(); return true }) // as the watch does when a connection drops
			}
			r.waitWithin(t, "the connection again", daemonWait, func() bool {
				return onLoop(r, func() bool { return r.h.connected && r.h.session.Gen() != gen && r.h.session.Version() == serves })
			})
			if r.kept("backend restarted") {
				t.Error("a restart is told of before the installed autodoc has answered")
			}
			if !made {
				g.says(t, "exit--restart", strconv.Itoa(exitCannotServe))
			}
			g.says(t, "go--restart", "")
			if made {
				r.waitKept(t, "backend restarted: autodoc v1 → v2")
				return
			}
			r.waitKept(t, "restart refused")
			if r.kept("backend restarted") || !onLoop(r, func() bool { return r.h.connected && !r.h.restartAccepted }) {
				t.Error("a restart that was refused is told of as made, or its mark stays")
			}
		})
	}
}

// TestARestartThatNamesTheSameRunWasNotMade: the installed autodoc exits well and names the run that
// was to be stopped, which serves on. That is told of as a failure, never as a restart, and the mark
// goes back.
func TestARestartThatNamesTheSameRunWasNotMade(t *testing.T) {
	t.Parallel()
	sock := restartSock(t)
	startDaemonWith(t, sock, map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{version: "v1"})
	g := newProductRig(t, "v2")
	g.finds(t, sock) // what --restart prints too
	r := g.run(t)
	r.ready(t)
	onLoop(r, func() bool { r.h.restartConfirmed(r.h.connectedTarget()); return true })
	r.waitKept(t, "the backend asked about still serves")
	if r.kept("backend restarted") || onLoop(r, func() bool { return r.h.restartAccepted || r.h.restarting || !r.h.connected }) {
		t.Error("told of as a restart, or its mark stays, or the connection went")
	}
}

// TestOneRestartIsMadeAtATime: a restart is confirmed twice, and asked for again from the menu, while
// the installed autodoc is at the first. It is run once. It fails, and an older backend that answers
// by then is offered a restart: no second one kept the first's mark.
func TestOneRestartIsMadeAtATime(t *testing.T) {
	t.Parallel()
	sock, other := restartSock(t), restartSock(t)
	a := startDaemonWith(t, sock, map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{version: "v1"})
	g := newProductRig(t, "v2")
	g.finds(t, sock)
	r := g.run(t)
	r.ready(t)
	g.says(t, "wait--restart", "")
	g.says(t, "exit--restart", "1")
	onLoop(r, func() bool {
		target := r.h.connectedTarget() // two questions about it were open
		r.h.restartConfirmed(target)
		r.h.restartConfirmed(target)
		r.h.startRestart()
		return true
	})
	r.waitWithin(t, "the installed autodoc's restart", daemonWait, func() bool { return len(g.restarts(t)) == 1 })
	r.waitKept(t, "restart: one is under way already")
	otherDaemonAs(t, other, rpc.Protocol-1, "run-old")
	g.names(t, printedDaemon{Address: other, Instance: "run-old"})
	g.says(t, "go--restart", "")
	r.waitKept(t, "autodoc exited with 1")
	a.stop()
	if _, offered := r.refused(t); !offered {
		t.Error("the backend there now is offered no restart, though none was made")
	}
	if n := len(g.restarts(t)); n != 1 {
		t.Errorf("the installed autodoc was run for %d restarts, want one", n)
	}
}

// TestARestartThatHangsEnds: the installed autodoc never ends a restart. It is ended in time, and told
// of, and another restart can be asked for.
func TestARestartThatHangsEnds(t *testing.T) {
	sm := tune(t)
	sm.productRestart = 2 * time.Second
	sock := restartSock(t)
	startDaemonWith(t, sock, map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{version: "v1"})
	g := newProductRig(t, "v2")
	g.finds(t, sock)
	g.says(t, "hang--restart", "")
	r := g.run(t)
	r.ready(t)
	onLoop(r, func() bool { r.h.restartConfirmed(r.h.connectedTarget()); return true })
	r.waitKept(t, "the installed autodoc did not finish in time")
	if onLoop(r, func() bool { return r.h.restarting || r.h.restartAccepted || !r.h.connected }) {
		t.Error("the restart is under way still, or its mark stays, or the connection went")
	}
	r.h.p.Post(r.h.startRestart)
	r.s.WaitFor(t, "the question again", func(sc string) bool { return strings.Contains(flat(sc), "Restart the backend (autodoc v1)?") })
}

// TestARefusalShownDuringARestartIsAskedAgain: the backend the window was on goes while the installed
// autodoc is at a restart, and an older one answers. The dialog offers no restart then, as one is
// under way. The restart fails, and the dialog is about the backend there, with one offered.
func TestARefusalShownDuringARestartIsAskedAgain(t *testing.T) {
	t.Parallel()
	sock, other := restartSock(t), restartSock(t)
	a := startDaemonWith(t, sock, map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{version: "v1"})
	g := newProductRig(t, "v2")
	g.finds(t, sock)
	r := g.run(t)
	r.ready(t)
	g.says(t, "wait--restart", "")
	g.says(t, "exit--restart", "1")
	onLoop(r, func() bool { r.h.restartConfirmed(r.h.connectedTarget()); return true })
	r.waitWithin(t, "the installed autodoc's restart", daemonWait, func() bool { return len(g.restarts(t)) == 1 })
	otherDaemonAs(t, other, rpc.Protocol-1, "run-old")
	g.names(t, printedDaemon{Address: other, Instance: "run-old"})
	a.stop()
	if _, offered := r.refused(t); offered {
		t.Fatal("a restart is offered while one is under way")
	}
	g.says(t, "go--restart", "")
	r.waitWithin(t, "a restart offered of the backend there", daemonWait, func() bool {
		said, offered := r.refused(t)
		return offered && strings.Contains(said, "Restart Now stops it")
	})
}

// TestARefusalIsShownThoughTheInstalledAutodocHangs: the installed autodoc names the daemon, and then
// never says its version, or its range. The refusal is shown all the same once it has had its time:
// with the version unknown a restart is offered still, with the range unknown none is.
func TestARefusalIsShownThoughTheInstalledAutodocHangs(t *testing.T) {
	for _, c := range []struct {
		mode    string
		offered bool
	}{{"--version", true}, {"--contracts", false}} {
		t.Run(c.mode, func(t *testing.T) {
			sm := tune(t)
			sm.installedAsk = 2 * time.Second
			sock := restartSock(t)
			otherDaemonAs(t, sock, rpc.Protocol-1, "run-old")
			g := newProductRig(t, "v2")
			g.says(t, "hang"+c.mode, "")
			g.names(t, printedDaemon{Address: sock, Instance: "run-old"})
			r := g.run(t)
			said, offered := r.refused(t)
			if offered != c.offered || c.offered && !strings.Contains(said, "autodoc ?") {
				t.Errorf("a restart offered: %v, want %v; the dialog says %q", offered, c.offered, said)
			}
		})
	}
}

// ownFeature is a program's own feature, with a command.
type ownFeature struct{ c feature.Core }

func (ownFeature) Name() string          { return "standin-own" }
func (ownFeature) State() map[string]any { return map[string]any{"App.standInSays": "here"} }
func (ownFeature) Commands() map[string]feature.Command {
	return map[string]feature.Command{"App.standInGo": feature.None(func() {})}
}
func (f ownFeature) Catalog() []feature.Entry {
	return []feature.Entry{feature.Builtin("standin.go", "go", "App.standInGo()", func() { f.c.Notify("the program's own") })}
}

// TestAProductsWindowIsItsOwn: the program's feature is in, and AutoDoc's agents, their crew and
// their inbox are out: no command of theirs is listed, and one a layout still names does nothing.
// The program's folders hold what AutoDoc's do for AutoDoc, no update is looked for, and About is
// the program's. AutoDoc's own window has none of this changed.
func TestAProductsWindowIsItsOwn(t *testing.T) {
	t.Parallel()
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	p := standInProduct(t)
	p.Features = func(c feature.Core) []feature.Feature { return []feature.Feature{ownFeature{c}} }
	theirs := []string{"agent.toggle", "agent.setup", "prefs.agent_profiles", "agent.bell"}
	r := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{AboutInfo: AboutInfo{Version: "v9"}}, p))
	r.ready(t)
	listed := func(r *running, id string) bool {
		return onLoop(r, func() bool { return r.h.reg.Catalog.Lookup(id) != nil })
	}
	if !listed(r, "standin.go") || r.source("App.standInSays") != "here" {
		t.Error("the program's own feature is not in its window")
	}
	for _, id := range theirs {
		if listed(r, id) {
			t.Errorf("%s is listed in another program's window", id)
		}
	}
	if err := onLoop(r, func() error { return r.h.reg.Handlers["App.toggleAgent"](nil) }); err != nil {
		t.Errorf("a layout's App.toggleAgent(): %v", err)
	}
	if onLoop(r, func() bool { return r.h.panelOpen["agent"] || r.h.mismatchOpen }) || r.source("App.agentShown") != "false" {
		t.Error("App.toggleAgent() opened the agents' panel")
	}
	if card := r.source(feature.TextSource(feature.Leader)); strings.Contains(card, feature.GroupAgents) || !strings.Contains(card, "PANELS") {
		t.Errorf("SPC's card offers agents, or nothing:\n%s", card)
	}
	h := r.h
	if h.cfgDir != p.ConfigDir || h.graphUserFile != filepath.Join(p.ConfigDir, "graph.toml") || h.releaseVersion() != "" || h.canUpdate() {
		t.Errorf("the protected folder %q, the graph file %q, the version to update %q", h.cfgDir, h.graphUserFile, h.releaseVersion())
	}
	if got := r.source("App.aboutHeadline"); got != "Stand-in v9" {
		t.Errorf("About is headed %q", got)
	}
	r.waitWithin(t, "the workspace remembered in the program's own folder", daemonWait, func() bool {
		b, _ := os.ReadFile(lastWorkspace(p.StateDir))
		return strings.TrimSpace(string(b)) == "kb"
	})

	own := runTUI(t, NewSession(d.sock, nil), Options{AboutInfo: AboutInfo{Version: "v9"}})
	own.ready(t)
	for _, id := range theirs {
		if !listed(own, id) {
			t.Errorf("%s is not listed in AutoDoc's own window", id)
		}
	}
	if card := own.source(feature.TextSource(feature.Leader)); !strings.Contains(card, feature.GroupAgents) {
		t.Errorf("AutoDoc's own card has no agents:\n%s", card)
	}
	if got := own.source("App.aboutHeadline"); got != "AutoDoc v9" {
		t.Errorf("AutoDoc's About is headed %q", got)
	}
}

// TestAProductSaysWhoItIs: a program without a name or a title, one under AutoDoc's own names, and
// one whose folders or whose autodoc are not absolute paths is refused before anything runs.
func TestAProductSaysWhoItIs(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*Product){
		"no name": func(p *Product) { p.Name = "" }, "no title": func(p *Product) { p.Title = "" },
		"AutoDoc's name": func(p *Product) { p.Name = rpc.TUIName }, "no autodoc": func(p *Product) { p.Autodoc = "" },
		"a relative config folder": func(p *Product) { p.ConfigDir = "config" }, "a relative state folder": func(p *Product) { p.StateDir = "state" },
	} {
		p := standInProduct(t)
		change(p)
		if err := p.valid(); err == nil {
			t.Errorf("%s: not refused", name)
		}
		if err := Launch(context.Background(), LaunchOptions{Product: p}); err == nil {
			t.Errorf("%s: launched", name)
		}
	}
}

// TestTheDaemonIsLookedForSeldom: twice as long is waited each time, up to a minute, whether none answered or
// one did that this program can't use; after a connection that held it starts over.
func TestTheDaemonIsLookedForSeldom(t *testing.T) {
	for _, is := range []error{errors.New("none answers"), nil} {
		now, asked := time.Unix(1000, 0), 0
		find := seldom(func(context.Context) (client.Found, error) { asked++; return client.Found{}, is }, func() time.Time { return now })
		during := func(seconds int) (at []int) {
			for s := range seconds {
				was := asked
				if _, err := find(t.Context()); asked == was && err == nil || is != nil && !errors.Is(err, is) {
					t.Fatalf("after %d s: %v", s, err)
				}
				if asked > was {
					at = append(at, s)
				}
				now = now.Add(time.Second)
			}
			return at
		}
		if at, want := during(200), []int{0, 2, 6, 14, 30, 62, 122, 182}; !slices.Equal(at, want) {
			t.Errorf("%v: asked after %v s, want %v", is, at, want)
		}
		now = now.Add(time.Hour) // connected meanwhile
		if at, want := during(7), []int{0, 2, 6}; !slices.Equal(at, want) {
			t.Errorf("%v: after a connection, asked after %v s, want %v", is, at, want)
		}
	}
}

// TestAProductWithoutAnAutodocSaysSo in its window, and connects once one is installed there.
func TestAProductWithoutAnAutodocSaysSo(t *testing.T) {
	g := newProductRig(t, "v9")
	g.p.Needs = "v9"
	bin := g.p.Autodoc
	g.p.Autodoc = filepath.Join(t.TempDir(), filepath.Base(bin)) // with the .exe that Windows runs it by
	r := g.run(t)
	said, offered := r.refused(t)
	if offered || !strings.Contains(said, "none was found on this computer. Install AutoDoc v9 or newer") {
		t.Errorf("a restart offered: %v; it says %q", offered, said)
	}
	sock := restartSock(t)
	startDaemonWith(t, sock, map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{version: "v9"})
	g.finds(t, sock)
	if err := os.Symlink(bin, g.p.Autodoc); err != nil { // installed meanwhile
		t.Skip(err)
	}
	onLoop(r, func() bool { r.h.retryMismatch(); return true })
	r.waitWithin(t, "the daemon", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.connected && !r.h.mismatchOpen })
	})
}

// TestAnOlderAutodocThatRunsStill: a program that says what it needs names releases, not protocols, when the
// right one is installed and the old one runs yet.
func TestAnOlderAutodocThatRunsStill(t *testing.T) {
	sock := restartSock(t)
	otherDaemonAs(t, sock, rpc.Protocol-1, "run-old")
	g := newProductRig(t, "v9")
	g.p.Needs = "v9"
	g.names(t, printedDaemon{Address: sock, Instance: "run-old"})
	r := g.run(t)
	said, offered := r.refused(t)
	if want := fmt.Sprintf("needs AutoDoc v9 or newer. AutoDoc v9 is installed, but an older one, v-p%d, still runs", rpc.Protocol-1); !offered || !strings.Contains(said, want) || strings.Contains(said, "protocol") {
		t.Errorf("a restart offered: %v; it says %q, want %q in it", offered, said, want)
	}
}
