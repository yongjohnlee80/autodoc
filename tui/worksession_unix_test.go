//go:build unix

package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/crew/crewtest"
	"github.com/yongjohnlee80/autodoc/internal/agentserver"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
	"github.com/yongjohnlee80/golib/tui/pty"
)

// TestAShellOutlivesItsWindow: with what it was doing, and it is back once the next window opens its
// terminal panel, not before. Closed there, it is gone.
func TestAShellOutlivesItsWindow(t *testing.T) {
	m := crew.New(crewtest.NewMem(time.Now))
	sock := make(chan string, 1)
	session, _ := heldSession(t, sock)
	options := func() Options {
		return Options{seams: seamsWithEnv(t, nil, "PATH="+programsPath(), "SHELL=/bin/sh", "PS1=$ "), work: session()}
	}
	agentDir := agentsFolder(t)
	d, r, _ := runSetupTUIOn(t, agentDir, nil, "", nil, options(), map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{crew: m, ids: true})
	sock <- d.sock
	onLoop(r, func() bool { r.h.terminals.openTerminalPanel(); return true })
	r.waitWithin(t, "the shell", agentStartWait, func() bool { return strings.Contains(r.s.String(), "$") })
	r.keys(t, append(decltest.Type("left=over; echo said $((40+2))"), enter())...)
	r.waitWithin(t, "its answer", agentStartWait, func() bool { return strings.Contains(r.s.String(), "said 42") })
	onLoop(r, func() bool { r.h.p.Quit(); return true })
	<-r.s.Quit()
	r.h.reg.Stopped()

	opt := options()
	opt.AgentDir, opt.ConfigPath = agentDir, agentConfig
	r = runTUI(t, NewSession(d.sock, nil), opt)
	r.connected(t)
	r.waitWithin(t, "word of the shell", daemonWait, func() bool { return r.noticed("A terminal runs on in this session") })
	if strings.Contains(r.s.String(), "said 42") {
		t.Error("the terminal panel opened by itself")
	}
	onLoop(r, func() bool { r.h.terminals.openTerminalPanel(); return true })
	r.waitWithin(t, "the shell as it was", agentStartWait, func() bool { return strings.Contains(r.s.String(), "said 42") })
	r.keys(t, append(decltest.Type("echo still $left"), enter())...)
	r.waitWithin(t, "the same shell", agentStartWait, func() bool { return strings.Contains(r.s.String(), "still over") })
	if n := onLoop(r, func() int { p, _ := r.h.terminals.panel(); return len(p.Tabs()) }); n != 1 {
		t.Errorf("the panel has %d tabs", n)
	}
	r.keys(t, append(decltest.Type("exit"), enter())...)
	r.waitWithin(t, "its end", agentStartWait, func() bool {
		return onLoop(r, func() bool { p, _ := r.h.terminals.panel(); return len(p.Tabs()) == 0 })
	})
	if w, err := r.h.work.now(); err == nil {
		w.End()
	}
}

// TestTheHoldOfASession: a window that has just left is waited for, one that stays is not for long; and
// an agent that is started before the window is attached, and runs there already, is shown.
func TestTheHoldOfASession(t *testing.T) {
	sock := make(chan string, 1)
	sock <- "/nowhere" // no daemon: the crew is away, and the session is held all the same
	session, _ := heldSession(t, sock)
	ctx := context.Background()
	one, two := session(), session()
	scribe := agents.HostedAgent{Codename: "scribe"}
	cat := pty.Cmd{Path: "/bin/sh", Args: []string{"-c", "exec cat"}, Dir: "/", Rows: 5, Cols: 20}
	if _, err := one.run(cat, scribe, agentserver.Plan{}); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(leaving/4, one.leave)
	if _, err := two.run(cat, scribe, agentserver.Plan{}); err != nil {
		t.Fatalf("just after another window left: %v", err)
	}
	two.leave()
	three := session()
	w, err := three.attached(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(w.Terminals()); n != 1 {
		t.Errorf("the agent runs %d times", n)
	}
	at := time.Now()
	if _, err := session().attached(ctx); err == nil || time.Since(at) > 3*leaving {
		t.Errorf("a window that stays: %v, after %v", err, time.Since(at))
	}
	w.End()
}
