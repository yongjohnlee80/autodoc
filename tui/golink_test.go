package tui

import (
	"context"
	"testing"
)

// A link that can't be followed is not followed to somewhere else: one that several documents answer to names them
// all and says so, a draft's has no folder to start from, and one to a place in this note, or that is no address at
// all, opens nothing.
func TestALinkThatLeadsNowhereOpensNothing(t *testing.T) {
	t.Parallel()
	r := attached(t, startDaemon(t, map[string][]string{"kb": {"src.md", "see [[dup]]\n", "one/dup.md", "# One\n", "two/dup.md", "# Two\n"}}))
	browsed := make(chan string, 4)
	onLoop(r, func() bool {
		r.h.browser = func(_ context.Context, u string) error { browsed <- u; return nil }
		r.h.htmlLink("other.md") // in the draft that is open at the start
		return true
	})
	r.waitNotice(t, "the note is not on disk yet")

	r.openByPicker(t, "src.md")
	r.waitFile(t, "src.md")
	r.page("see [[dup]]\n", 1, 7)
	onLoop(r, func() bool { r.h.followLink(); return true })
	r.waitNotice(t, "[[dup]] names several documents")

	before := onLoop(r, func() int {
		for _, href := range []string{"#a-heading", "", "http://[no-address"} {
			r.h.htmlLink(href)
		}
		return len(r.h.noticeLog.Items)
	})
	r.h.p.Post(func() { r.h.htmlLink("https://example.com/last") }) // behind whatever the three would have begun
	if got := <-browsed; got != "https://example.com/last" || len(browsed) != 0 {
		t.Errorf("the browser was given %q first, and %d more", got, len(browsed))
	}
	if path, n := onLoop(r, func() string { return r.h.file.path }), onLoop(r, func() int { return len(r.h.noticeLog.Items) }); path != "src.md" || n != before {
		t.Errorf("%s is open, with %d notices more; want src.md, and nothing said", path, n-before)
	}
}

// TestAGatedScriptsLinkIsHeldToItsWorkspace: a link a script follows to a document is asked for as the script's own
// open, within its bounds, and never as the user's: this daemon refuses every bounded one, so it opens nothing.
func TestAGatedScriptsLinkIsHeldToItsWorkspace(t *testing.T) {
	t.Parallel()
	g := newGatedRig(t)
	g.openByPicker(t, "a.md")
	g.waitFile(t, "a.md")
	g.page("see [[a]]\n", 1, 7)
	g.mustRun(t, "follow")
	g.waitKept(t, "a script may not open it")
}
