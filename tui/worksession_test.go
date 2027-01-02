package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/crew/crewtest"
	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/worksession"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/internal/usershell"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
)

// heldSession is a session whose process this test plays, on the daemon at sock: the host is the real
// one, its connections and its programs too. over is closed once it has ended.
func heldSession(t *testing.T, sock <-chan string) (ws func() *workSession, over chan struct{}) {
	t.Helper()
	return heldSessionOf(t, sock, true)
}

// heldSessionOf is heldSession of a process that serves the page, or of an older one, which doesn't.
func heldSessionOf(t *testing.T, sock <-chan string, page bool) (ws func() *workSession, over chan struct{}) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ws") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	over = make(chan struct{})
	started := false
	start := func(ctx context.Context, id string) error {
		if started {
			return sessionhost.ErrRuns
		}
		started = true
		if err := os.MkdirAll(sessionhost.Folder(dir), 0o700); err != nil {
			return err
		}
		ln, err := ipc.Listen(ipc.AddrIn(sessionhost.Folder(dir), id+".sock"), nil)
		if err != nil {
			return err
		}
		d := client.NewSession(<-sock, nil).As("autodoc-session")
		proc, _ := crew.ProcRef(os.Getpid())
		h := sessionhost.New(sessionhost.Options{Session: id, Product: agents.HostProduct, Daemon: d, Scope: "autodoc:session-" + id, Proc: proc})
		if page {
			at := ipc.AddrIn(sessionhost.Folder(dir), id+".ed")
			pages, err := ipc.Listen(at, nil)
			if err != nil {
				return err
			}
			h.ServeEditor(pages, at)
		}
		go func() { _ = h.Serve(ln); d.Close(); close(over) }()
		return nil
	}
	return func() *workSession { return &workSession{id: "trial", fresh: !started, stateDir: dir, start: start} }, over
}

// TestAgentsOutliveTheirWindow: an agent started in a session's own process goes on when its window
// quits, with its crew session and its credential, and the next window has its tab, its screen and its
// keys. Closing it there ends it, and its crew session.
func TestAgentsOutliveTheirWindow(t *testing.T) {
	heardDir, agentDir := t.TempDir(), agentsFolder(t)
	agent := hearingAgent(t, heardDir)
	profiles := []agents.AgentProfile{{Name: "Scribe", Codename: "scribe", Command: agentCall(agent, "scribe")}, {Name: "Critic", Codename: "critic", Command: agentCall(agent, "critic")}}
	mem := crewtest.NewMem(time.Now)
	m := crew.New(mem)
	sock := make(chan string, 1)
	session, over := heldSession(t, sock)
	options := func() Options {
		s := seamsWithEnv(t, nil, "PATH="+programsPath())
		s.agentSetupRun = func(string, string, string, []string, []string) (crew.Setup, error) { return crew.Setup{}, nil }
		s.agentCommandCheck = func(usershell.Shell, string, []string) error { return nil }
		return Options{seams: s, work: session()}
	}
	d, r, _ := runSetupTUIOn(t, agentDir, profiles, "", nil, options(), map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{crew: m, ids: true})
	sock <- d.sock
	r.waitWithin(t, "the window holds the session's scope", daemonWait, func() bool {
		s, _, _ := heldScope(r)
		return s == "autodoc:session-trial"
	})
	onLoop(r, func() bool { _, err := r.h.agents.StartInstance(r.h.agents.Profiles()[0]); return err == nil })
	r.waitAgentStarted(t, "scribe")
	r.waitWithin(t, "its crew session", agentStartWait, func() bool { return len(liveAgents(t, m)) == 1 })
	contexts := func() []string {
		var out []string
		_ = filepath.WalkDir(agentDir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.Contains(p, ".autodoc-crew") {
				out = append(out, p)
			}
			return nil
		})
		return out
	}
	before := contexts()
	if len(before) == 0 {
		t.Fatal("no context file: the test looks in the wrong place")
	}

	onLoop(r, func() bool { r.h.p.Quit(); return true })
	r.waitWithin(t, "the window gone", daemonWait, func() bool { w, _ := r.h.work.now(); return w == nil })
	<-r.s.Quit()
	r.h.reg.Stopped()
	time.Sleep(100 * time.Millisecond) // for what a quit might end
	if live := liveAgents(t, m); len(live) != 1 {
		t.Fatalf("after the window quit the crew has %v", live)
	}
	if after := contexts(); len(after) != len(before) {
		t.Fatalf("its context files were %v, and are %v", before, after)
	}

	opt := options()
	opt.AgentDir, opt.ConfigPath = agentDir, agentConfig
	r = runTUI(t, NewSession(d.sock, nil), opt)
	r.connected(t)
	r.waitWithin(t, "its tab in the next window", agentStartWait, func() bool {
		return onLoop(r, func() bool { return len(r.h.agents.RunningCodenames()) == 1 })
	})
	r.waitAgentStarted(t, "scribe") // what it wrote for the first window
	r.waitAgentRunning(t)
	r.keys(t, decltest.Type("hello again")...)
	r.waitWithin(t, "what is typed", agentStartWait, func() bool { return strings.Contains(heardRaw(heardDir, "scribe"), "hello again") })

	r.waitWithin(t, "the session's layout", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.layoutKnown }) })
	// a shell with no tab yet is told of once an attach, though the preferences are read at each change
	if got, want := onLoop(r, func() [2]int {
		told := func() (n int) {
			for _, it := range r.h.noticeLog.Items {
				if strings.Contains(it.Text, "A terminal runs on in this session") {
					n++
				}
			}
			return n
		}
		shells := func(s []runningShell) { r.h.work.mu.Lock(); r.h.work.shells = s; r.h.work.mu.Unlock() }
		shells([]runningShell{{label: "sh"}})
		defer shells(nil)
		r.h.answersRead()
		r.h.answersRead()
		once := told()
		r.h.joinedSession() // the same attach, told of after the preferences were read
		if n := told(); n != once {
			t.Errorf("the attach told of the shell again: %d times", n)
		}
		r.h.work.shellsSaid = nil // as after another
		r.h.answersRead()
		again := told()
		// the session is another window's, or gone: its shells are no news here, whatever was said before
		attached := func(w *sessionhost.Window) (was *sessionhost.Window) {
			r.h.work.mu.Lock()
			defer r.h.work.mu.Unlock()
			was, r.h.work.w = r.h.work.w, w
			return was
		}
		was := attached(nil)
		r.h.answersRead()
		r.h.work.shellsSaid = nil
		r.h.answersRead()
		attached(was)
		if n := told(); n != again {
			t.Errorf("told of the shell %d times with no session attached", n-again)
		}
		return [2]int{once, again}
	}), [2]int{1, 2}; got != want {
		t.Errorf("told of the shell %v times, want %v", got, want)
	}

	// and an agent that this window starts itself, in the same crew scope and epoch
	onLoop(r, func() bool { _, err := r.h.agents.StartInstance(r.h.agents.Profiles()[1]); return err == nil })
	r.waitWithin(t, "a second agent, in the crew", agentStartWait, func() bool { return len(liveAgents(t, m)) == 2 })
	r.waitAgentStarted(t, "critic")
	if err := onLoop(r, func() error { return r.h.agents.RemoveInstance("critic") }); err != nil {
		t.Fatal(err)
	}
	if err := onLoop(r, func() error { return r.h.agents.RemoveInstance("scribe") }); err != nil {
		t.Fatal(err)
	}
	r.waitWithin(t, "its crew session's end", agentStartWait, func() bool { return len(liveAgents(t, m)) == 0 })
	w, err := r.h.work.now()
	if err != nil {
		t.Fatal(err)
	}
	w.End()
	select {
	case <-over:
	case <-time.After(10 * time.Second):
		t.Error("the session's process did not end")
	}
}

// TestAnotherWindowTakesTheSession: it is asked first, has the agents when the user agrees, and the
// window that had them says so, and ends none of them, nor their credentials.
func TestAnotherWindowTakesTheSession(t *testing.T) {
	heardDir, agentDir := t.TempDir(), agentsFolder(t)
	profiles := []agents.AgentProfile{{Name: "Scribe", Codename: "scribe", Command: agentCall(hearingAgent(t, heardDir), "scribe")}}
	m := crew.New(crewtest.NewMem(time.Now))
	sock := make(chan string, 1)
	session, _ := heldSession(t, sock)
	options := func() Options {
		s := seamsWithEnv(t, nil, "PATH="+programsPath())
		s.agentSetupRun = func(string, string, string, []string, []string) (crew.Setup, error) { return crew.Setup{}, nil }
		s.agentCommandCheck = func(usershell.Shell, string, []string) error { return nil }
		return Options{seams: s, work: session()}
	}
	d, one, _ := runSetupTUIOn(t, agentDir, profiles, "", nil, options(), map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{crew: m, ids: true})
	sock <- d.sock
	one.waitWithin(t, "the window holds the session's scope", daemonWait, func() bool { _, _, ok := heldScope(one); return ok })
	onLoop(one, func() bool { _, err := one.h.agents.StartInstance(one.h.agents.Profiles()[0]); return err == nil })
	one.waitAgentStarted(t, "scribe")
	one.waitWithin(t, "its crew session", agentStartWait, func() bool { return len(liveAgents(t, m)) == 1 })

	opt := options()
	opt.AgentDir, opt.ConfigPath = agentDir, agentConfig
	two := runTUI(t, NewSession(d.sock, nil), opt)
	two.connected(t)
	two.waitWithin(t, "the question", daemonWait, func() bool { return strings.Contains(two.s.String(), "Take this session over?") })
	if n := onLoop(two, func() int { return len(two.h.agents.RunningCodenames()) }); n != 0 || one.noticed("took the session") {
		t.Error("the session was taken before the user agreed")
	}
	two.keys(t, decltest.Type("t")...)
	two.waitWithin(t, "the agent in the window that took it", agentStartWait, func() bool {
		return onLoop(two, func() bool { return len(two.h.agents.RunningCodenames()) == 1 })
	})
	one.waitWithin(t, "the other window's word", daemonWait, func() bool { return one.noticed("Another window took the session kb, ") })
	one.waitWithin(t, "its tabs' end", daemonWait, func() bool {
		return onLoop(one, func() bool { return len(one.h.agents.RunningCodenames()) == 0 })
	})
	one.waitWithin(t, "its tab gone", daemonWait, func() bool {
		return !strings.Contains(one.s.String(), "× scribe") && !strings.Contains(one.s.String(), "scribe !")
	})
	if one.noticed("exited") || strings.Contains(one.s.String(), "process exited") || strings.Contains(one.s.String(), "Cleanup failed") {
		t.Error("the window says that an agent exited that goes on")
	}
	if id := one.h.work.ID(); onLoop(one, func() bool { return one.h.ownSession(id) }) || !onLoop(two, func() bool { return two.h.ownSession(id) }) {
		t.Error("the session is not that of the window that took it, and of no other")
	}
	if name := onLoop(one, func() string { return one.h.sessionName }); name != "" {
		t.Errorf("the status line of the first names %q still", name)
	}
	if live := liveAgents(t, m); len(live) != 1 {
		t.Errorf("the crew has %v", live)
	}
	two.keys(t, decltest.Type("mine now")...)
	two.waitWithin(t, "what is typed", agentStartWait, func() bool { return strings.Contains(heardRaw(heardDir, "scribe"), "mine now") })
	if w, err := two.h.work.now(); err == nil {
		w.End()
	}
	two.waitWithin(t, "the session's end said", daemonWait, func() bool { return two.noticed("The process of the session kb, ") })
}

// TestAgentsOfACrewThatWasLetGo have their tabs in the next window all the same, and a start of one that
// runs shows it, and never a second one.
func TestAgentsOfACrewThatWasLetGo(t *testing.T) {
	heardDir, agentDir := t.TempDir(), agentsFolder(t)
	agent := hearingAgent(t, heardDir)
	scribe := agents.AgentProfile{Name: "Scribe", Codename: "scribe", Command: agentCall(agent, "scribe")}
	critic := agents.AgentProfile{Name: "Critic", Codename: "critic", Command: agentCall(agent, "critic")}
	m := crew.New(crewtest.NewMem(time.Now))
	sock := make(chan string, 1)
	session, _ := heldSession(t, sock)
	options := func() Options {
		s := seamsWithEnv(t, nil, "PATH="+programsPath())
		s.agentSetupRun = func(string, string, string, []string, []string) (crew.Setup, error) { return crew.Setup{}, nil }
		s.agentCommandCheck = func(usershell.Shell, string, []string) error { return nil }
		return Options{seams: s, work: session()}
	}
	d, r, _ := runSetupTUIOn(t, agentDir, []agents.AgentProfile{scribe, critic}, "", nil, options(), map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{crew: m, ids: true})
	sock <- d.sock
	r.waitWithin(t, "the scope", daemonWait, func() bool { _, _, ok := heldScope(r); return ok })
	for i, name := range []string{"scribe", "critic"} {
		onLoop(r, func() bool { _, err := r.h.agents.StartInstance(r.h.agents.Profiles()[i]); return err == nil })
		r.waitAgentStarted(t, name)
	}
	r.waitWithin(t, "their crew sessions", agentStartWait, func() bool { return len(liveAgents(t, m)) == 2 })
	onLoop(r, func() bool { r.h.p.Quit(); return true })
	<-r.s.Quit()
	r.h.reg.Stopped()
	if err := m.LetGo(context.Background(), "autodoc:session-trial", 1); err != nil {
		t.Fatal(err)
	}
	// the critic's profile is gone meanwhile
	if err := d.db.SetPreference(context.Background(), agents.PrefAgentProfiles, agents.AgentProfilesJSON([]agents.AgentProfile{scribe})); err != nil {
		t.Fatal(err)
	}
	opt := options()
	opt.AgentDir, opt.ConfigPath = agentDir, agentConfig
	r = runTUI(t, NewSession(d.sock, nil), opt)
	r.connected(t)
	r.waitWithin(t, "the scribe's tab", agentStartWait, func() bool { return len(onLoop(r, r.h.agents.RunningCodenames)) == 1 })
	r.waitAgentStarted(t, "scribe")
	r.waitWithin(t, "word of the critic", daemonWait, func() bool { return r.noticed("critic still runs in this session") })
	terminals := func() int { w, _ := r.h.work.now(); return len(w.Terminals()) }
	if n := terminals(); n != 2 {
		t.Fatalf("the session has %d terminals", n)
	}
	onLoop(r, func() bool { _, err := r.h.agents.StartInstance(critic); return err == nil }) // its profile is back
	r.waitWithin(t, "the critic's tab", agentStartWait, func() bool { return len(onLoop(r, r.h.agents.RunningCodenames)) == 2 })
	r.waitAgentStarted(t, "critic")
	w, err := r.h.work.now()
	if err != nil {
		t.Fatal(err)
	}
	w.Leave()
	again, err := sessionhost.Connect(context.Background(), r.h.work.stateDir, "trial", agents.HostProduct, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ts := again.Terminals(); len(ts) != 2 {
		t.Errorf("a second copy was started: %+v", ts)
	}
	again.End()
}

// TestQuittingASession: nothing runs, and it ends unasked; something does, and the user is asked. Cancel
// changes nothing, Keep it live is under Enter and keeps it, and End it leaves no program and no
// credential behind.
func TestQuittingASession(t *testing.T) {
	for _, answer := range []string{"nothing runs", "keep", "end"} {
		t.Run(answer, func(t *testing.T) {
			heardDir, agentDir := t.TempDir(), agentsFolder(t)
			profiles := []agents.AgentProfile{{Name: "Scribe", Codename: "scribe", Command: agentCall(hearingAgent(t, heardDir), "scribe")}}
			m := crew.New(crewtest.NewMem(time.Now))
			sock := make(chan string, 1)
			session, over := heldSession(t, sock)
			s := seamsWithEnv(t, nil, "PATH="+programsPath())
			s.agentSetupRun = func(string, string, string, []string, []string) (crew.Setup, error) { return crew.Setup{}, nil }
			s.agentCommandCheck = func(usershell.Shell, string, []string) error { return nil }
			d, r, _ := runSetupTUIOn(t, agentDir, profiles, "", nil, Options{seams: s, work: session()}, map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{crew: m, ids: true})
			sock <- d.sock
			r.waitWithin(t, "the scope", daemonWait, func() bool { _, _, ok := heldScope(r); return ok })
			if answer != "nothing runs" {
				onLoop(r, func() bool { _, err := r.h.agents.StartInstance(r.h.agents.Profiles()[0]); return err == nil })
				r.waitAgentStarted(t, "scribe")
				r.waitWithin(t, "its crew session", agentStartWait, func() bool { return len(liveAgents(t, m)) == 1 })
				ask := func() {
					t.Helper()
					onLoop(r, func() bool { r.h.quit(); return true })
					r.waitWithin(t, "the question", daemonWait, func() bool {
						return strings.Contains(r.s.String(), "Keep this session live?") && strings.Contains(r.s.String(), "Still running: Scribe")
					})
				}
				ask()
				r.keys(t, decltest.Type("c")...)
				r.waitWithin(t, "the question gone", daemonWait, func() bool { return !strings.Contains(r.s.String(), "Keep this session live?") })
				ask()
				if answer == "keep" {
					r.keys(t, enter())
				} else {
					r.keys(t, decltest.Type("e")...)
				}
			} else {
				onLoop(r, func() bool { r.h.quit(); return true })
			}
			select {
			case <-r.s.Quit():
			case <-time.After(20 * time.Second):
				t.Fatalf("it doesn't quit:\n%s", r.s)
			}
			r.h.reg.Stopped()
			r.h.endWork()
			contexts := 0
			_ = filepath.WalkDir(agentDir, func(p string, e os.DirEntry, err error) error {
				if err == nil && !e.IsDir() && strings.Contains(p, ".autodoc-crew") {
					contexts++
				}
				return nil
			})
			if answer == "keep" {
				select {
				case <-over:
					t.Error("the session ended")
				case <-time.After(300 * time.Millisecond):
				}
				if len(liveAgents(t, m)) != 1 || contexts == 0 {
					t.Errorf("the crew has %v, and %d credentials are left", liveAgents(t, m), contexts)
				}
				w, err := session().attached(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				w.End()
				return
			}
			select {
			case <-over:
			case <-time.After(20 * time.Second):
				t.Fatal("the session goes on")
			}
			if len(liveAgents(t, m)) != 0 || contexts != 0 {
				t.Errorf("the crew has %v, and %d credentials are left", liveAgents(t, m), contexts)
			}
		})
	}
}

func heldScope(r *running) (scope string, epoch int64, ok bool) {
	onLoop(r, func() bool { scope, epoch, ok = r.h.crew.Held(); return ok })
	return
}

// liveAgents are the crew's agents with a live session.
func liveAgents(t *testing.T, m *crew.Manager) []string {
	t.Helper()
	l, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range l {
		if e.Presence != crew.PresenceEnded {
			out = append(out, e.Codename)
		}
	}
	return out
}

// TestAStartWhileTheAgentsAreRejoined finds the agent that runs, so that no second one is started; the
// agent is given out once, and one that got its tab is not given again.
func TestAStartWhileTheAgentsAreRejoined(t *testing.T) {
	sock := make(chan string, 1)
	sock <- filepath.Join(t.TempDir(), "nobody.sock")
	session, _ := heldSession(t, sock)
	s := session()
	w, err := s.attached(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer w.End()
	names := func(l []agents.RunningAgent) (out []string) {
		for _, a := range l {
			out = append(out, a.Codename)
		}
		return out
	}
	for _, c := range []string{"milo", "nora", "iris"} {
		s.agents = append(s.agents, agents.RunningAgent{HostedAgent: agents.HostedAgent{Codename: c}})
	}
	s.rejoin(func(all []agents.RunningAgent) []agents.RunningAgent {
		if got := names(all); !slices.Equal(got, []string{"milo", "nora", "iris"}) {
			t.Fatalf("those without a tab are %v", got)
		}
		if got := names(s.untabbed("milo")); !slices.Equal(got, []string{"milo"}) { // its own start, off the loop
			t.Errorf("a start of milo meanwhile finds %v", got)
		}
		return []agents.RunningAgent{all[0], all[2]} // milo has an instance, iris no profile; nora has her tab
	})
	if got := s.untabbedNames(); !slices.Equal(got, []string{"iris"}) {
		t.Errorf("then without a tab: %v", got)
	}
	if l := s.untabbed("nora"); len(l) != 0 {
		t.Errorf("nora is given out twice")
	}
}

// TestASessionStartedAgainIsAnother: a session that is ended elsewhere, while its window stays, is over,
// with its history; the one that the window starts in its place has an id and a history of its own.
func TestASessionStartedAgainIsAnother(t *testing.T) {
	db, err := openDaemonStoreAt(t, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	dir, err := os.MkdirTemp("", "ws") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(sessionhost.Folder(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	sock := make(chan string, 2)
	proc, _ := crew.ProcRef(os.Getpid())
	var hosts sync.WaitGroup
	defer hosts.Wait()
	start := func(_ context.Context, id string) error {
		ln, err := ipc.Listen(ipc.AddrIn(sessionhost.Folder(dir), id+".sock"), nil)
		if err != nil {
			return err
		}
		d := client.NewSession(<-sock, nil).As("autodoc-session")
		h := sessionhost.New(sessionhost.Options{Session: id, Product: agents.HostProduct, Daemon: d, Scope: "autodoc:session-" + id, Proc: proc, Journal: filepath.Join(sessionhost.Folder(dir), id+".events")})
		hosts.Add(1)
		go func() { defer hosts.Done(); _ = h.Serve(ln); d.Close() }()
		return nil
	}
	work := &workSession{id: "asked", stateDir: dir, start: start} // no process of that name runs
	d, r, _ := runSetupTUIOn(t, agentsFolder(t), nil, "", nil, Options{seams: seamsWithEnv(t, nil, "PATH="+programsPath()), work: work},
		map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{crew: crew.New(crewtest.NewMem(time.Now)), ids: true,
			modules: []module.Module{worksession.New(db, func(string) bool { return false })}})
	sock <- d.sock
	sock <- d.sock
	states := func() map[string]string {
		l, err := db.WorkSessions(context.Background(), agents.HostProduct, 10)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, w := range l {
			out[w.ID] = w.State
		}
		return out
	}
	r.waitWithin(t, "the scope", daemonWait, func() bool { _, _, ok := heldScope(r); return ok })
	time.Sleep(200 * time.Millisecond)
	if n := len(states()); n != 0 {
		t.Errorf("an empty session is in the store")
	}
	onLoop(r, func() bool { r.h.sessionList.open(); return true })
	r.waitWithin(t, "the empty one in its own list", daemonWait, func() bool { return strings.Contains(r.s.String(), "this window") })
	time.Sleep(200 * time.Millisecond)
	if strings.Contains(r.s.String(), "no such session") {
		t.Error("its row says an error")
	}
	onLoop(r, func() bool { r.h.closeDialog("sessions"); return true })
	onLoop(r, func() bool { r.h.layoutEvery = 20 * time.Millisecond; r.h.openPath("a.md"); return true })
	r.waitWithin(t, "the first in the store", agentStartWait, func() bool { return len(states()) == 1 })
	laid := func(id string) bool {
		w, _, err := db.WorkSession(context.Background(), id)
		return err == nil && strings.Contains(w.Layout, "a.md")
	}
	r.waitWithin(t, "what is open in the first", agentStartWait, func() bool { return laid(work.ID()) })
	first := work.ID()
	if first == "asked" || states()[first] != store.WorkLive {
		t.Fatalf("the first is %q, the store has %v", first, states())
	}
	if err := sessionhost.End(context.Background(), dir, first); err != nil {
		t.Fatal(err)
	}
	r.waitWithin(t, "the second in the store", agentStartWait, func() bool { return len(states()) == 2 })
	second := work.ID()
	r.waitWithin(t, "the end of the first", daemonWait, func() bool { return states()[first] == store.WorkEnded })
	r.waitWithin(t, "the same, open in the second, though nothing changed", agentStartWait, func() bool { return laid(second) })
	if second == first || states()[second] != store.WorkLive {
		t.Errorf("the second is %q, the store has %v", second, states())
	}
	if _, events, err := db.WorkSession(context.Background(), second); err != nil || len(events) == 0 || events[0].What != store.WorkMade || events[0].No != 1 {
		t.Errorf("the second's history is %+v, %v", events, err)
	}
	w, err := work.now()
	if w == nil {
		t.Fatal(err)
	}
	w.End()
}

// TestQuittingWhileAnAgentStarts asks, as for one that runs, by the name its tab says; the too-small screen's Quit can't, and keeps
// the session live.
func TestQuittingWhileAnAgentStarts(t *testing.T) {
	m := crew.New(crewtest.NewMem(time.Now))
	sock := make(chan string, 1)
	session, over := heldSession(t, sock)
	agentDir := agentsFolder(t)
	hold := make(chan struct{})
	s := seamsWithEnv(t, nil, "PATH="+programsPath())
	s.agentSetupRun = func(string, string, string, []string, []string) (crew.Setup, error) { <-hold; return crew.Setup{}, nil }
	s.agentCommandCheck = func(usershell.Shell, string, []string) error { return nil }
	profiles := []agents.AgentProfile{{Name: "The Scribe", Codename: "scribe", Command: agentCall(hearingAgent(t, t.TempDir()), "scribe")}}
	d, r, _ := runSetupTUIOn(t, agentDir, profiles, "", nil, Options{seams: s, work: session()}, map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{crew: m, ids: true})
	sock <- d.sock
	r.waitWithin(t, "the scope", daemonWait, func() bool { _, _, ok := heldScope(r); return ok })
	onLoop(r, func() bool { _, err := r.h.agents.StartInstance(r.h.agents.Profiles()[0]); return err == nil })
	if got := onLoop(r, func() []string { return r.h.runningInSession() }); !slices.Equal(got, []string{"The Scribe"}) {
		t.Errorf("while it starts, what runs is %v", got)
	}
	onLoop(r, func() bool { r.h.quit(); return true })
	r.waitWithin(t, "the question", daemonWait, func() bool { return strings.Contains(r.s.String(), "Still running: The Scribe") })
	r.keys(t, decltest.Type("c")...)
	r.waitWithin(t, "the question gone", daemonWait, func() bool { return !strings.Contains(r.s.String(), "Still running") })
	close(hold)
	r.waitWithin(t, "its crew session", agentStartWait, func() bool { return len(liveAgents(t, m)) == 1 })
	r.shrink(t, true)
	r.s.WaitForText(t, "Screen too small")
	r.keys(t, key('q'))
	select {
	case <-r.s.Quit():
	case <-time.After(daemonWait):
		t.Fatal("it doesn't quit")
	}
	r.h.reg.Stopped()
	r.h.endWork()
	select {
	case <-over:
		t.Error("the session ended, though nobody was asked")
	case <-time.After(300 * time.Millisecond):
	}
	w, err := session().attached(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	w.End()
}

// TestASessionThatAnswersBadly is given no second one beside it: somebody listens at its address and
// says nothing that a session's process does.
func TestASessionThatAnswersBadly(t *testing.T) {
	dir, err := os.MkdirTemp("", "ws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(sessionhost.Folder(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(ipc.AddrIn(sessionhost.Folder(dir), "odd.sock"), nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	started := false
	s := &workSession{id: "odd", stateDir: dir, start: func(context.Context, string) error { started = true; return nil }}
	if _, err := s.attached(t.Context()); err == nil || started || s.ID() != "odd" {
		t.Errorf("it answers %v, another was started: %v, its id is %q", err, started, s.ID())
	}
	_ = ln.Close()
	_, _ = s.attached(t.Context())
	if !started || s.ID() == "odd" {
		t.Errorf("with nobody there, one was started: %v, its id is %q", started, s.ID())
	}
}

// TestARunThatEndsWithNoWordKeepsTheSession: a loop that ends on a panic tells no feature that it stops.
// The session goes on all the same, and its agents' credentials are not this window's to clear up.
func TestARunThatEndsWithNoWordKeepsTheSession(t *testing.T) {
	agentDir := agentsFolder(t)
	m := crew.New(crewtest.NewMem(time.Now))
	sock := make(chan string, 1)
	session, over := heldSession(t, sock)
	s := seamsWithEnv(t, nil, "PATH="+programsPath())
	s.agentSetupRun = func(string, string, string, []string, []string) (crew.Setup, error) { return crew.Setup{}, nil }
	s.agentCommandCheck = func(usershell.Shell, string, []string) error { return nil }
	profiles := []agents.AgentProfile{{Name: "Scribe", Codename: "scribe", Command: agentCall(hearingAgent(t, t.TempDir()), "scribe")}}
	d, r, _ := runSetupTUIOn(t, agentDir, profiles, "", nil, Options{seams: s, work: session()}, map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{crew: m, ids: true})
	sock <- d.sock
	r.waitWithin(t, "the scope", daemonWait, func() bool { _, _, ok := heldScope(r); return ok })
	onLoop(r, func() bool { _, err := r.h.agents.StartInstance(r.h.agents.Profiles()[0]); return err == nil })
	r.waitAgentStarted(t, "scribe")
	r.waitWithin(t, "its crew session", agentStartWait, func() bool { return len(liveAgents(t, m)) == 1 })
	contexts := func() (n int) {
		_ = filepath.WalkDir(agentDir, func(p string, e os.DirEntry, err error) error {
			if err == nil && !e.IsDir() && strings.Contains(p, ".autodoc-crew") {
				n++
			}
			return nil
		})
		return n
	}
	before := contexts()
	if before == 0 {
		t.Fatal("the agent has no credential: this shows nothing")
	}
	onLoop(r, func() bool { r.h.stopped(); return true }) // and Stopping never ran
	if n := contexts(); n != before || len(liveAgents(t, m)) != 1 {
		t.Errorf("of %d credentials %d are left, the crew has %v", before, n, liveAgents(t, m))
	}
	select {
	case <-over:
		t.Error("the session ended")
	case <-time.After(300 * time.Millisecond):
	}
	w, err := session().attached(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	w.End()
}

// TestAWindowWithoutACrewHasItsSession: another program's window attaches as it starts, with no daemon there;
// again when the session's process is gone; and once another window that has the session has left.
func TestAWindowWithoutACrewHasItsSession(t *testing.T) {
	dir, err := os.MkdirTemp("", "ws") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(sessionhost.Folder(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	fails := 1 // the first start fails
	var hosts sync.WaitGroup
	defer hosts.Wait()
	start := func(_ context.Context, id string) error {
		mu.Lock()
		defer mu.Unlock()
		if fails > 0 {
			fails--
			return errors.New("no room for a process")
		}
		ln, err := ipc.Listen(ipc.AddrIn(sessionhost.Folder(dir), id+".sock"), nil)
		if err != nil {
			return err
		}
		h := sessionhost.New(sessionhost.Options{Session: id, Product: agents.HostProduct, Lonely: 200 * time.Millisecond})
		hosts.Add(1)
		go func() { defer hosts.Done(); _ = h.Serve(ln) }()
		return nil
	}
	window := func(work *workSession) *running {
		p := standInProduct(t)
		nobody := NewSession(filepath.Join(t.TempDir(), "nobody.sock"), nil)
		opt := productOptions(Options{work: work, seams: seamsFor(t)}, p)
		h := newHost(nobody.As(p.Name).NoOlder(), opt)
		h.folderGone = "/src/away"
		h.attachEvery = 50 * time.Millisecond
		s := decltest.RunWith(t, 100, 30, h.attach, h.options(opt)...)
		t.Cleanup(h.cancel)
		return &running{h: h, s: s}
	}
	has := func(w *workSession) func() bool { return func() bool { x, _ := w.now(); return x != nil } }
	work := &workSession{id: "first", fresh: true, stateDir: dir, start: start}
	r := window(work)
	r.waitWithin(t, "attached, at the second try and with no daemon", daemonWait, has(work))
	r.waitWithin(t, "the failure said", daemonWait, func() bool { return r.said("no room for a process") == 1 })
	r.waitWithin(t, "that its folder is gone", daemonWait, func() bool { return r.said("The folder /src/away, where the session was, is gone.") == 1 })
	was := work.ID()
	if err := sessionhost.End(context.Background(), dir, was); err != nil {
		t.Fatal(err)
	}
	r.waitWithin(t, "attached to a new process", daemonWait, func() bool { return work.ID() != was && has(work)() })

	other := &workSession{id: work.ID(), stateDir: dir, start: start}
	r2 := window(other)
	r2.s.WaitForText(t, "Take this session over?")
	if has(other)() {
		t.Error("it was taken unasked")
	}
	onLoop(r, func() bool { work.leave(); return true })
	r2.waitWithin(t, "the session, once the first window left it", daemonWait, has(other))
	if x, _ := other.now(); x != nil {
		x.End()
	}
}

// TestTakingASessionWhileATryIsUnderWay: the try that finds it busy takes it, when the user has agreed since
// it began, and doesn't leave that to the next.
func TestTakingASessionWhileATryIsUnderWay(t *testing.T) {
	dir, err := os.MkdirTemp("", "ws") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(sessionhost.Folder(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(ipc.AddrIn(sessionhost.Folder(dir), "a.sock"), nil)
	if err != nil {
		t.Fatal(err)
	}
	over := make(chan struct{})
	go func() {
		defer close(over)
		_ = sessionhost.New(sessionhost.Options{Session: "a", Product: agents.HostProduct}).Serve(ln)
	}()
	defer func() { _ = sessionhost.End(context.Background(), dir, "a"); <-over }()
	has, err := sessionhost.Connect(t.Context(), dir, "a", agents.HostProduct, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &workSession{id: "a", stateDir: dir}
	said := time.AfterFunc(leaving/4, func() { s.mu.Lock(); s.take = true; s.mu.Unlock() })
	defer said.Stop()
	w, err := s.attached(t.Context())
	if err != nil {
		t.Fatalf("it is not taken: %v", err)
	}
	defer w.Leave()
	<-has.Done()
	if !errors.Is(has.Err(), sessionhost.ErrTaken) {
		t.Errorf("the other window is told %v", has.Err())
	}
}

// TestAWindowWhoseSessionCantBegin is told so before it shows, and one whose session runs starts none.
func TestAWindowWhoseSessionCantBegin(t *testing.T) {
	no := errors.New("no process can be started here")
	s := &workSession{id: "a", fresh: true, stateDir: t.TempDir(), start: func(context.Context, string) error { return no }}
	if err := s.first(t.Context()); !errors.Is(err, no) {
		t.Errorf("it says %v", err)
	}
	sock := make(chan string, 1)
	sock <- filepath.Join(t.TempDir(), "nobody.sock")
	session, _ := heldSession(t, sock)
	one := session()
	if err := one.first(t.Context()); err != nil || one.ID() != "trial" {
		t.Fatalf("the first start: %v, as %s", err, one.ID())
	}
	two := session()
	two.start = func(context.Context, string) error { return no }
	if err := two.first(t.Context()); err != nil || two.ID() != "trial" {
		t.Errorf("one that runs: %v, as %s", err, two.ID())
	}
	w, err := one.attached(t.Context())
	if err != nil || one.ID() != "trial" {
		t.Fatalf("the window has it: %v, as %s", err, one.ID())
	}
	w.End()
}
