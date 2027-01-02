package agents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/agentserver"
	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/internal/usershell"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/golib/tui/pty"
	widgetcore "github.com/yongjohnlee80/golib/tui/widget/core"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

type modelRemoval struct {
	done chan struct{}
	err  error
}

func (r *modelRemoval) Done() <-chan struct{}      { return r.done }
func (r *modelRemoval) Wait(context.Context) error { <-r.done; return r.err }
func (*modelRemoval) Generation() int              { return 1 }

type modelPanel struct {
	owner     *identityHost
	configs   map[terminal.TerminalTabID]feature.TerminalConfig
	tabs      []terminal.TerminalTab
	active    terminal.TerminalTabID
	next      int
	resumed   []terminal.TerminalTabID // each Resume's tab
	modes     []string                 // each SetMode, tab:mode
	startErr  error                    // what Start answers instead of starting, when set
	selectErr error                    // what Select answers instead of selecting, when set
	removal   *modelRemoval
	addMenu   func() []widgetcore.MenuItemModel
	tabMenu   func(terminal.TerminalTabID) []widgetcore.MenuItemModel
	// starts runs a tab's starter at Start, as the terminal does, and keeps what each failed one
	// said on its screen (reported, tab: error); unset, Start only marks the tab running
	starts   bool
	reported []string
	// hold keeps each StartAsync until the test releases it (release): a start in flight
	hold bool
	held []heldStart
}

// fakeSeams are the program's seams as the agents' cells set them (agentSeams): its environment
// (nil, AutoDoc's own), the wait for an agent server's socket, whether a first run offers the agent
// setup, how the setup finds the CLIs (nil, on the PATH) and whether a first run's Vim question is
// still to be asked.
type fakeSeams struct {
	env             procenv.Env
	serverReady     time.Duration
	offerAgentSetup bool
	lookAgentCLI    func(string) (string, error)
	vimPending      bool
	// the agents' hooks (agentSeams), each nil or "" for the program's own
	setupRun     func(kind, dir, workspace string, command, environ []string) (crew.Setup, error)
	spawn        func(pty.Cmd) (terminal.TerminalProcess, error)
	commandCheck func(shell usershell.Shell, command string, env []string) error
	codexHere    func(environ []string, args ...string) error
	agentBin     string
}

// newFakeSeams are the program's seams as the agents' cells start from them, as the host's test
// program sets its own: a server's socket waited for 10 s, no first-run setup offered (a setup cell
// turns it on), no Vim question pending, and
// no command looked up on a PATH (a cell of that check sets commandOnPath).
func newFakeSeams() *fakeSeams {
	return &fakeSeams{serverReady: 10 * time.Second, commandCheck: noCommandCheck}
}

func (s *fakeSeams) Env() procenv.Env                           { return s.env }
func (s *fakeSeams) ServerReady() time.Duration                 { return s.serverReady }
func (s *fakeSeams) OfferAgentSetup() bool                      { return s.offerAgentSetup }
func (s *fakeSeams) LookAgentCLI() func(string) (string, error) { return s.lookAgentCLI }
func (s *fakeSeams) VimQuestionPending(feature.PrefsView) bool  { return s.vimPending }
func (s *fakeSeams) SetupRun() func(kind, dir, workspace string, command, environ []string) (crew.Setup, error) {
	return s.setupRun
}
func (s *fakeSeams) Spawn() func(pty.Cmd) (terminal.TerminalProcess, error) { return s.spawn }
func (s *fakeSeams) CommandCheck() func(shell usershell.Shell, command string, env []string) error {
	return s.commandCheck
}
func (*fakeSeams) Hosted() func(pty.Cmd, HostedAgent, agentserver.Plan) (terminal.TerminalProcess, error) {
	return nil
}
func (s *fakeSeams) CodexHere() func(environ []string, args ...string) error { return s.codexHere }
func (s *fakeSeams) AgentBin() string                                        { return s.agentBin }

// fakeSeamsOf is the fake seams a cell made a's agents with (testAgents): a cell sets its own hook
// there before the agents use it.
func fakeSeamsOf(a *Agents) *fakeSeams { return a.seams.(*fakeSeams) }

// noCommandCheck checks no command: the cells' profiles name programs that don't exist ("one",
// "two").
func noCommandCheck(usershell.Shell, string, []string) error { return nil }

// testAgents is newAgents for cells whose profiles name programs that don't exist ("one", "two"),
// on newFakeSeams: their commands aren't looked up on a PATH.
func testAgents(c AgentHost, dir, config string) *Agents {
	return testAgentsWith(c, newFakeSeams(), dir, config)
}

// testAgentsWith is testAgents with the seams s (a test's tune, its environment's included).
func testAgentsWith(c AgentHost, s AgentSeams, dir, config string) *Agents {
	return NewAgents(c, s, dir, config)
}

func (p *modelPanel) SameOwner(other feature.TerminalPanel) bool {
	peer, ok := other.(*modelPanel)
	return ok && p == peer
}
func (p *modelPanel) Shutdown() feature.TerminalCompletion {
	for i := range p.tabs {
		p.tabs[i].Running = false
	}
	if p.removal == nil {
		p.removal = &modelRemoval{done: make(chan struct{})}
		close(p.removal.done)
	}
	return p.removal
}

func (p *modelPanel) Add(label string, config feature.TerminalConfig) (terminal.TerminalTabID, error) {
	p.next++
	id := terminal.TerminalTabID(fmt.Sprintf("tab-%d", p.next))
	if p.configs == nil {
		p.configs = map[terminal.TerminalTabID]feature.TerminalConfig{}
	}
	p.configs[id] = config
	p.tabs = append(p.tabs, terminal.TerminalTab{ID: id, Label: label})
	if p.owner != nil && len(config.Args) > 0 {
		p.owner.configuredCommand = config.Args[len(config.Args)-1]
	}
	return id, nil
}
func (p *modelPanel) Select(id terminal.TerminalTabID) error {
	if p.selectErr != nil {
		return p.selectErr
	}
	p.active = id
	return nil
}

// heldStart is a StartAsync the model holds (hold): its tab and its done.
type heldStart struct {
	id   terminal.TerminalTabID
	done func(error)
}

// StartAsync is Start, answered at once, unless the model holds its starts: then it waits for
// release, as a start in flight does.
func (p *modelPanel) StartAsync(id terminal.TerminalTabID, done func(error)) {
	if p.hold {
		p.held = append(p.held, heldStart{id, done})
		return
	}
	err := p.Start(id)
	if done != nil {
		done(err)
	}
}

// release lands held start i: the tab starts, and its done is answered.
func (p *modelPanel) release(i int) {
	h := p.held[i]
	err := p.Start(h.id)
	if h.done != nil {
		h.done(err)
	}
}

func (p *modelPanel) Start(id terminal.TerminalTabID) error {
	if p.startErr != nil {
		return p.startErr
	}
	if cfg, ok := p.configs[id]; ok && p.starts && cfg.Start != nil {
		// as the terminal does: its starter's error is shown in the tab, which stays stopped
		if _, err := cfg.Start(pty.Cmd{Path: cfg.Command, Args: cfg.Args, Dir: cfg.Dir}); err != nil {
			p.reported = append(p.reported, string(id)+": "+err.Error())
			return err
		}
	}
	for i := range p.tabs {
		if p.tabs[i].ID == id {
			p.tabs[i].Running = true
			p.tabs[i].Generation++
			return nil
		}
	}
	return ErrAgentUnavailable
}

// Resume keeps the tab it was asked for.
func (p *modelPanel) Resume(id terminal.TerminalTabID) error {
	p.resumed = append(p.resumed, id)
	return nil
}

func (p *modelPanel) SetMode(id terminal.TerminalTabID, mode terminal.TerminalMode) error {
	p.modes = append(p.modes, fmt.Sprintf("%s:%v", id, mode))
	return nil
}
func (p *modelPanel) Remove(id terminal.TerminalTabID) (feature.TerminalRemoval, error) {
	if p.owner != nil && p.owner.stopErr != nil {
		return nil, p.owner.stopErr
	}
	if p.removal == nil {
		p.removal = &modelRemoval{done: make(chan struct{})}
		close(p.removal.done)
	}
	return p.removal, nil
}
func (*modelPanel) ForceRemove(terminal.TerminalTabID) error { return nil }

// Activity is idle: a model panel's tabs run no shell whose foreground could be asked.
func (*modelPanel) Activity(terminal.TerminalTabID) terminal.TerminalActivity {
	return terminal.TerminalIdle
}
func (p *modelPanel) Tabs() []terminal.TerminalTab {
	return append([]terminal.TerminalTab(nil), p.tabs...)
}
func (p *modelPanel) Active() terminal.TerminalTabID             { return p.active }
func (*modelPanel) Actions(func(), func(terminal.TerminalTabID)) {}
func (p *modelPanel) Menus(add func() []widgetcore.MenuItemModel, tab func(terminal.TerminalTabID) []widgetcore.MenuItemModel) {
	p.addMenu, p.tabMenu = add, tab
}

func (p *modelPanel) exit(id terminal.TerminalTabID, code int) {
	for i := range p.tabs {
		if p.tabs[i].ID == id {
			p.tabs[i].Running = false
		}
	}
	if config, found := p.configs[id]; found && config.Exited != nil {
		config.Exited(code)
	}
}

func (c *identityHost) Terminals(string) (feature.TerminalPanel, error) {
	if c.panel == nil {
		c.panel = &modelPanel{owner: c}
	}
	return c.panel, nil
}
func (c *identityHost) OpenDrawer(id string)  { c.opened = append(c.opened, id) }
func (c *identityHost) CloseDrawer(id string) { c.closed = append(c.closed, id) }
func (c *identityHost) Post(fn func()) {
	c.postMu.Lock()
	defer c.postMu.Unlock()
	c.posts = append(c.posts, fn)
}
func (c *identityHost) After(d time.Duration, fn func()) {
	c.delays = append(c.delays, d)
	c.afters = append(c.afters, fn)
}

// fireAfters runs the waits After scheduled, as their timers would, then what they posted.
func (c *identityHost) fireAfters() {
	for len(c.afters) > 0 {
		afters := c.afters
		c.afters = nil
		for _, f := range afters {
			f()
		}
		c.drainPosts()
	}
}
func (c *identityHost) Ticket(_ *uint64, _ feature.TicketScope) feature.Ticket {
	epoch := c.epoch
	return feature.NewTicket(func() bool { return c.epoch == epoch })
}
func (c *identityHost) Ask(q feature.Question) feature.Asked {
	c.questions = append(c.questions, q)
	return feature.Asked{}
}
func (c *identityHost) drainPosts() {
	for {
		c.postMu.Lock()
		posts := c.posts
		c.posts = nil
		c.postMu.Unlock()
		if len(posts) == 0 {
			return
		}
		for _, f := range posts {
			f()
		}
	}
}

// settle runs what a held removal's retirement posts, as the loop would, until done holds.
func (c *identityHost) settle(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s never came", what)
		}
		c.drainPosts()
	}
}

func modelAgents(t *testing.T) (*Agents, *identityHost) {
	t.Helper()
	c := newIdentityHost(`[{"name":"One","command":"one","codename":"one"},{"name":"Two","command":"two","codename":"two"}]`)
	c.ws = feature.Workspace{Name: "kb", Root: t.TempDir()}
	a := testAgents(c, t.TempDir(), "")
	return a, c
}

func retainModelInstance(a *Agents, c *identityHost, code, label string) {
	panel, _ := c.Terminals("agentView")
	id, _ := panel.Add(label, feature.TerminalConfig{})
	_ = panel.Start(id)
	p, exists := a.Profile(code)
	if !exists {
		p = AgentProfile{Name: label, Codename: code, Command: "orphan"}
	}
	a.instances[code] = &AgentInstance{profile: p, tab: id, token: "retained-" + code, running: true, owner: panel, generation: 1, workspace: c.ws}
	a.instanceOrder = append(a.instanceOrder, code)
	a.selectedAgent, a.agentRunning, a.agentRunningLabel = code, code, label
}

func TestAgentInstancesRunTogetherAndRefsDoNotFollowRestarts(t *testing.T) {
	a, c := modelAgents(t)
	one, _ := a.Profile("one")
	two, _ := a.Profile("two")
	first, err := a.StartInstance(one)
	if err != nil {
		t.Fatal(err)
	}
	old := feature.AgentRef{Codename: "one", Instance: first.token}
	if _, err := a.StartInstance(two); err != nil {
		t.Fatal(err)
	}
	if !first.running || len(a.AgentEntries()) != 2 || !a.instances["two"].running {
		t.Fatal("starting another agent stopped the first")
	}
	c.panel.exit(first.tab, 0)
	if _, err := a.StartInstance(one); err != nil {
		t.Fatal(err)
	}
	callbacks := 0
	err = a.HandTask(old, feature.TaskRef{Title: "task", Path: taskFile("/tasks/task.md")}, "work", func(error) { callbacks++ })
	if !errors.Is(err, ErrAgentStale) || callbacks != 0 || len(c.posts) != 0 {
		t.Fatal("stale ref was accepted or completed")
	}
}

func TestHandTaskStoppedConsentRevalidatesAndNeverSendsAfterCancellation(t *testing.T) {
	for _, ending := range []string{"no", "workspace", "profile", "shutdown", "yes"} {
		t.Run(ending, func(t *testing.T) {
			a, c, s := crewedAgents(t)
			done := 0
			var outcome error
			if err := a.HandTask(feature.AgentRef{Codename: "reader"}, feature.TaskRef{Title: "task", Path: taskFile("/tasks/task.md")}, "work", func(err error) { done++; outcome = err }); err != nil {
				t.Fatal(err)
			}
			if len(c.questions) != 1 || len(a.instances) != 0 {
				t.Fatal("stopped target started before consent")
			}
			q := c.questions[0]
			switch ending {
			case "no":
				q.OnCancel()
			case "workspace":
				c.epoch++
				q.OnYes()
			case "profile":
				c.p.values[PrefAgentProfiles] = `[]`
				q.OnYes()
			case "shutdown":
				a.Stopping()
				q.OnCancel()
			case "yes":
				q.OnYes()
			}
			c.drainPosts()
			c.fireAfters()
			if done != 1 {
				t.Fatalf("completion count %d", done)
			}
			if ending == "yes" {
				if outcome != nil || len(s.sent) != 1 {
					t.Fatal("consented target was not started and delivered")
				}
			} else {
				if outcome == nil || len(a.instances) != 0 || len(s.sent) > 0 {
					t.Fatal("cancelled/stale request started or sent")
				}
			}
		})
	}
}

func TestHandTaskQueuedTargetReplacementAndSendFailureAreCompletionErrors(t *testing.T) {
	for _, failure := range []string{"replacement", "send"} {
		t.Run(failure, func(t *testing.T) {
			a, c, s := crewedAgents(t)
			instance := startOne(t, a, c, "reader")
			var outcome error
			calls := 0
			if err := a.HandTask(feature.AgentRef{Codename: "reader", Instance: instance.token}, feature.TaskRef{Title: "task", Path: taskFile("/task.md")}, "work", func(err error) { outcome = err; calls++ }); err != nil {
				t.Fatal(err)
			}
			if failure == "replacement" {
				instance.token = "replacement"
			} else {
				s.ring = errors.New("the answer was lost")
			}
			c.drainPosts()
			c.fireAfters()
			if outcome == nil || calls != 1 || failure == "replacement" && len(s.sent) != 0 {
				t.Fatal("deferred failure sent or missed completion")
			}
		})
	}
}

func TestStoppedAgentDoesNotRelabelItsOldWorkspaceConfiguration(t *testing.T) {
	a, c := modelAgents(t)
	p, _ := a.Profile("one")
	instance, err := a.StartInstance(p)
	if err != nil {
		t.Fatal(err)
	}
	oldConfig := c.panel.configs[instance.tab]
	c.panel.exit(instance.tab, 3)
	c.ws = feature.Workspace{Name: "other", Root: t.TempDir()}
	c.epoch++
	done := 0
	var outcome error
	if err := a.HandTask(feature.AgentRef{Codename: "one"}, feature.TaskRef{Title: "other task", Path: taskFile("/other/task.md")}, "work", func(err error) { done++; outcome = err }); err != nil {
		t.Fatal(err)
	}
	c.questions[len(c.questions)-1].OnYes()
	if done != 1 || !errors.Is(outcome, ErrAgentStale) || instance.running || instance.workspace.Name != "kb" {
		t.Fatal("workspace B reused or relabelled workspace A process")
	}
	if c.panel.configs[instance.tab].Dir != oldConfig.Dir || c.panel.configs[instance.tab].Args[len(oldConfig.Args)-1] != oldConfig.Args[len(oldConfig.Args)-1] {
		t.Fatal("refused cross-workspace start mutated old configuration")
	}
}

func TestParentRebuildRetiresOldRefsAndCreatesCurrentOwnerInstances(t *testing.T) {
	a, c := modelAgents(t)
	p, _ := a.Profile("one")
	instance, err := a.StartInstance(p)
	if err != nil {
		t.Fatal(err)
	}
	oldRef := feature.AgentRef{Codename: "one", Instance: instance.token}

	done := 0
	var outcome error
	if err := a.HandTask(oldRef, feature.TaskRef{Title: "queued", Path: taskFile("/task.md")}, "work", func(err error) { done++; outcome = err }); err != nil {
		t.Fatal(err)
	}
	c.panel = &modelPanel{owner: c, next: 100}
	c.drainPosts()
	if done != 1 || !errors.Is(outcome, ErrAgentStale) {
		t.Fatal("queued old-parent request sent or lost completion")
	}
	callbacks := 0
	if err := a.HandTask(oldRef, feature.TaskRef{Title: "stale", Path: taskFile("/task.md")}, "work", func(error) { callbacks++ }); !errors.Is(err, ErrAgentStale) || callbacks != 0 {
		t.Fatal("old ref survived parent retirement")
	}
	fresh, err := a.StartInstance(p)
	if err != nil {
		t.Fatal(err)
	}
	if fresh == instance || fresh.token == oldRef.Instance || !fresh.owner.SameOwner(c.panel) || fresh.tab == instance.tab {
		t.Fatal("new instance still belongs to rebuilt old parent")
	}
	if err := a.selectInstance(fresh); err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveInstance("one"); err != nil {
		t.Fatal(err)
	}
	if len(a.instances) != 0 {
		t.Fatal("current-owner removal used old-parent id")
	}
}

// TestUseAfterAParentRebuildNeverSelectsTheOldTab: the profiles dialog's Use, pressed after the
// terminal panel was rebuilt, retires the old parent's instance rather than selecting its tab on
// the new panel; once retired, Use starts a fresh instance on the current owner.
func TestUseAfterAParentRebuildNeverSelectsTheOldTab(t *testing.T) {
	a, c := modelAgents(t)
	p, _ := a.Profile("one")
	old, err := a.StartInstance(p)
	if err != nil {
		t.Fatal(err)
	}
	c.panel = &modelPanel{owner: c, next: 100} // the parent rebuilt (a reload)
	a.UseAgent(0)
	if c.panel.active == old.tab {
		t.Fatal("Use selected the old parent's tab on the new panel")
	}
	c.drainPosts() // the old owner's retirement completes
	a.UseAgent(0)
	fresh := a.instances["one"]
	if fresh == nil || fresh == old || !fresh.running || !fresh.owner.SameOwner(c.panel) || c.panel.active != fresh.tab {
		t.Fatalf("after retirement Use did not start a current-owner instance: %+v", fresh)
	}
}

// TestAStartOvertakenByARestartSetsNothingOfTheNewOne: an agent started, closed while its start is
// in flight, and started again: the first start, landing late, sets nothing of the new instance's
// (not running, not its generation), nor of the closed one's; the second's landing does. Each was
// starting meanwhile, so a delivery waits for it rather than finding it stopped.
func TestAStartOvertakenByARestartSetsNothingOfTheNewOne(t *testing.T) {
	a, c := modelAgents(t)
	one, _ := a.Profile("one")
	if _, err := c.Terminals("agentView"); err != nil { // the model panel, made when first asked for
		t.Fatal(err)
	}
	c.panel.hold = true
	first, err := a.StartInstance(one)
	if err != nil {
		t.Fatal(err)
	}
	if !first.starting || first.running {
		t.Fatalf("a start in flight: starting %v running %v, want starting", first.starting, first.running)
	}
	if err := a.RemoveInstance("one"); err != nil {
		t.Fatal(err)
	}
	second, err := a.StartInstance(one)
	if err != nil {
		t.Fatal(err)
	}
	if second == first || !second.starting {
		t.Fatal("the restart did not make a new instance, starting")
	}
	c.panel.release(0) // the first start lands late
	if second.running || second.generation != 0 || !second.starting {
		t.Fatalf("the first start's landing set the new instance's: running %v generation %d starting %v",
			second.running, second.generation, second.starting)
	}
	if first.running {
		t.Fatal("the closed instance's late start made it running")
	}
	c.panel.release(1)
	if !second.running || second.starting {
		t.Fatalf("the second start landed: running %v starting %v", second.running, second.starting)
	}
	for _, tab := range c.panel.Tabs() {
		if tab.ID == second.tab && second.generation != tab.Generation {
			t.Fatalf("the new instance's generation %d, its tab's %d", second.generation, tab.Generation)
		}
	}
}

// TestEachStartHasAnEditorTokenOfItsOwn: the editor socket knows an agent by the token its process was
// started with, and by no other: not once the process has ended, its start has failed or been refused, or
// its tab was closed. What its tab then starts again with the launch it has, on Enter, has a token that
// was never another's; a crew agent's tab starts nothing, and is given none.
func TestEachStartHasAnEditorTokenOfItsOwn(t *testing.T) {
	a, c := modelAgents(t)
	a.EditorPath = func() string { return "/run/the-editor.sock" }
	one, _ := a.Profile("one")
	// told is the token that the tab's next process gets: what its start reads off the loop
	told := func(in *AgentInstance) string {
		t.Helper()
		n := 0
		for _, kv := range in.launch.Load().environ {
			if strings.HasPrefix(kv, envEditorToken) {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("the launch holds %d tokens, want one", n)
		}
		return procenv.Env(in.launch.Load().environ).Get("AUTODOC_EDITOR_TOKEN")
	}
	seen := map[string]bool{}
	// fresh is that the socket knows tok as the agent's, and that no start had it before
	fresh := func(what, tok string) {
		t.Helper()
		if tok == "" || seen[tok] || a.AgentOfToken(tok) != "one" {
			t.Fatalf("%s: token used before %v, known as %q", what, seen[tok], a.AgentOfToken(tok))
		}
		seen[tok] = true
	}
	gone := func(what, tok string) {
		t.Helper()
		if by := a.AgentOfToken(tok); by != "" {
			t.Fatalf("%s: its token is still %q's", what, by)
		}
	}
	in, err := a.StartInstance(one)
	if err != nil {
		t.Fatal(err)
	}
	first := told(in)
	fresh("its first start", first)
	before := in.launch.Load()
	a.instanceExited(in, 0)
	gone("its process ended", first)
	second := told(in)
	fresh("Enter in its tab", second)
	if got := procenv.Env(before.environ).Get("AUTODOC_EDITOR_TOKEN"); got != first {
		t.Fatal("the launch published before was written over")
	}
	a.instanceExited(in, 1) // the one that Enter started
	gone("the one started again ended", second)
	fresh("Enter once more", told(in))

	c.panel.exit(in.tab, 0)
	if in, err = a.StartInstance(one); err != nil {
		t.Fatal(err)
	}
	third := told(in)
	fresh("the agents panel's start", third)
	if err := a.RemoveInstance("one"); err != nil {
		t.Fatal(err)
	}
	gone("its tab was closed", third)

	// a start that fails, and one that is refused
	c.panel.startErr, c.panel.hold = errors.New("no such program"), true
	if in, err = a.StartInstance(one); err != nil {
		t.Fatal(err)
	}
	tried := told(in)
	fresh("as it starts", tried)
	c.panel.release(len(c.panel.held) - 1)
	c.panel.hold = false
	gone("its start failed", tried)
	if len(a.editorTokens) != 1 {
		t.Fatalf("after a failed start %d tokens are known, want the next one's alone", len(a.editorTokens))
	}
	failed := told(in)
	fresh("Enter after a failed start", failed)
	a.refuse(c.panel, in, errors.New("its setup was refused"))
	gone("its start was refused", failed)
	c.panel.startErr = nil

	// a crew agent's: its tab starts nothing
	in.refusal, in.crewed = nil, true
	in.env = []string{envEditorToken + a.newEditorToken("one")}
	a.republishLaunch(in)
	crews := told(in)
	a.instanceExited(in, 0)
	gone("a crew agent ended", crews)
	if len(a.editorTokens) != 0 {
		t.Fatalf("%d tokens are known with no agent there, want none", len(a.editorTokens))
	}

	// an instance that ends late takes nothing from the one that runs under its codename now
	late := &AgentInstance{profile: one, env: []string{envEditorToken + crews}}
	now := a.newEditorToken("one")
	a.instanceExited(late, 0)
	if a.AgentOfToken(now) != "one" {
		t.Fatal("an instance that ended late took the token of the one that runs")
	}
}
