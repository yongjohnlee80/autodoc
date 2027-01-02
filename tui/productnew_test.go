package tui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// productnew_test.go: what another program does before a new project, and with no daemon.

// TestANewProjectIsAskedAboutFirst: a window whose session has a project asks over unsaved text before the new
// project's folder is made, and Stay leaves nothing made. Discard goes on, and the same text isn't asked about
// again. A window that goes on with its files, having no session or none with a project, isn't asked.
func TestANewProjectIsAskedAboutFirst(t *testing.T) {
	t.Parallel()
	root := ""
	p := standInProduct(t)
	p.Project = func() string { return root }
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "aaa\n"}})
	r := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{}, p))
	r.waitWithin(t, "the files listed", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && len(r.h.files.Paths) > 0 })
	})
	openIn(r, "kb", "a.md")
	r.waitFile(t, "a.md") // typed before, it would be in the draft that the file replaces
	r.typeInEditor(t, "X")
	dirty := func() bool { return onLoop(r, func() bool { return r.h.file.dirty }) }
	r.waitWithin(t, "unsaved text", daemonWait, dirty)
	made := 0
	before := func(work *workSession, project string) int {
		return onLoop(r, func() int {
			r.h.work, root, made = work, project, 0
			core{r.h}.BeforeNewProject(func() { made++ })
			r.h.work = nil
			return made
		})
	}
	if n := before(nil, "/src/greeter"); n != 1 {
		t.Errorf("with no session it went on %d times, want once", n)
	}
	if n := before(&workSession{id: "mine", product: p.Name}, ""); n != 1 {
		t.Errorf("with a session that has no project it went on %d times, want once", n)
	}
	const question = "Save them before you quit?"
	if strings.Contains(r.s.String(), question) {
		t.Fatal("it asked, and the window goes on")
	}
	mine := &workSession{id: "mine", product: p.Name}
	if n := before(mine, "/src/greeter"); n != 0 {
		t.Errorf("it went on %d times before the answer", n)
	}
	r.s.WaitForText(t, question)
	r.keys(t, key('t')) // Stay
	r.s.WaitFor(t, "stayed", func(sc string) bool { return !strings.Contains(sc, question) })
	if n := onLoop(r, func() int { return made }); n != 0 || !dirty() {
		t.Errorf("after Stay it went on %d times, and the text is unsaved: %v", n, dirty())
	}
	before(mine, "/src/greeter")
	r.s.WaitForText(t, question)
	r.keys(t, key('d')) // Discard
	r.waitWithin(t, "going on", daemonWait, func() bool { return onLoop(r, func() int { return made }) == 1 })
	if n := before(mine, "/src/greeter"); n != 1 || strings.Contains(r.s.String(), question) {
		t.Errorf("with nothing unsaved left it went on %d times, want once and unasked", n)
	}
}

// alone hears the program's start, and that no daemon answers.
type alone struct {
	c     feature.Core
	heard []string
}

func (*alone) Name() string                         { return "test-alone" }
func (*alone) State() map[string]any                { return nil }
func (*alone) Commands() map[string]feature.Command { return nil }
func (a *alone) Started()                           { a.heard = append(a.heard, "started") }
func (a *alone) Unconnected()                       { a.heard = append(a.heard, "unconnected") }

// TestAProgramHearsThatNoDaemonAnswers: once, however often it is tried, and not as the start, which comes with
// the first connection.
func TestAProgramHearsThatNoDaemonAnswers(t *testing.T) {
	t.Parallel()
	a := &alone{}
	p := standInProduct(t)
	p.Features = func(c feature.Core) []feature.Feature { a.c = c; return []feature.Feature{a} }
	sess := NewSession(ipc.ScratchAddr(t.TempDir(), "none.sock"), nil)
	sess.SetProbeWindow(200 * time.Millisecond)
	o := productOptions(Options{}, p)
	o.Product.Autodoc = filepath.Join(t.TempDir(), "autodoc") // whatever it is, no daemon comes of it
	r := runTUI(t, sess, o)
	heard := func() string { return onLoop(r, func() string { return strings.Join(a.heard, " ") }) }
	failed := func() bool { return onLoop(r, func() bool { return r.h.connectErr != nil && !r.h.connecting }) }
	r.waitWithin(t, "the connection failed", daemonWait, failed)
	t.Logf("the error is %v", onLoop(r, func() error { return r.h.connectErr }))
	first := heard()
	onLoop(r, func() bool { r.h.connectErr = nil; r.h.start(); return true })
	r.waitWithin(t, "it failed again", daemonWait, failed)
	if first != "unconnected" || heard() != first {
		t.Errorf("heard %q, and after a second try %q", first, heard())
	}
}
