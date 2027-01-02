package tui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	corecrew "github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/agentserver"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/tui/pty"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

// EnvSessionHost names the session in whose own process this window runs its agents
// (docs/decisions/sessions.md): one that runs is attached to, else a new one is started, with an id of its
// own (autodoc session list). It goes over [sessions] enabled; --session, --new and a relaunch go over it.
const EnvSessionHost = "AUTODOC_SESSION_HOST"

// AskSession stands for a new session, unless the user chooses one that is live as AutoDoc starts.
const AskSession = "?"

// FreshSession stands for a new session of another program's, with nothing asked.
const FreshSession = "+"

// workSession is the window's hold of that session. Its methods are safe on any goroutine; those that
// attach may take a while, and run off the loop.
type workSession struct {
	stateDir string
	product  string                                     // whose windows may attach
	start    func(ctx context.Context, id string) error // starts its process
	from     sessionFrom                                // whose layout it opens with; its own when none is named
	choose   bool                                       // the user is asked for another, when one is live. The loop's

	attaching  sync.Mutex // one attach at a time
	mu         sync.Mutex
	id         string // its process's: one that is started has a new one (attached)
	has        string // its crew scope, as its process said last
	fresh      bool   // id is new, and no process was started under it yet
	w          *sessionhost.Window
	agents     []agents.RunningAgent // the agents that ran at the attach and have no tab yet
	shells     []runningShell        // the shells that ran at the attach and have no tab yet
	why        error                 // why there is no window any more: it left, or another took it. It isn't attached again
	ending     bool                  // the user ended it: it is told as this window goes
	take       bool                  // the user agreed to take it from the window that has it
	asked      bool                  // and was asked, on the loop
	ran        string                // the session in which this window last started a program, running still or not
	shellsSaid *sessionhost.Window   // the attachment whose shells with no tab the user was told of. The loop's
	handed     map[string]bool       // the editor tokens that the session's process was given (handOver)
	// ended is told that the session's window is over though this one didn't leave: another took it, or
	// its process is gone. Set before the program runs; called off the loop.
	ended func(error)
	// edit answers the agents' calls of the page while this window has the session (Host.sessionEdit); nil
	// takes none. Set before the program runs; called off the loop.
	edit sessionhost.EditFunc
	// joined is told of each attach, however the crew is. Set before the program runs; called off the loop.
	joined func()
}

// workSessionOf is session id's, nil for none, whose process this program's own binary runs.
func workSessionOf(id, stateDir, configPath, agentDir string) (*workSession, error) {
	if id == "" {
		return nil, nil
	}
	choose := id == AskSession
	if choose {
		id = sessionhost.NewID()
	}
	if err := sessionhost.CheckID(id); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := []string{}
	if configPath != "" {
		if configPath, err = filepath.Abs(configPath); err != nil {
			return nil, err
		}
		args = append(args, "--config", configPath)
	}
	if agentDir != "" {
		if agentDir, err = filepath.Abs(agentDir); err != nil {
			return nil, err
		}
		args = append(args, "--session-agents", agentDir)
	}
	return &workSession{id: id, fresh: choose, stateDir: stateDir, product: agents.HostProduct, choose: choose, start: func(ctx context.Context, id string) error {
		return sessionhost.Start(ctx, sessionhost.Launch{Exe: exe, Args: append(slices.Clone(args), "--session-host", id),
			StateDir: stateDir, Session: id, Product: agents.HostProduct})
	}}, nil
}

// crewWait is how long a claim waits for the session's process to have its scope.
const crewWait = 10 * time.Second

// attachEvery is how often a window without a crew tries again to attach: as often as a claim is.
const attachEvery = 30 * time.Second

// ID is the session's, which changes when its process is gone and another is started.
func (s *workSession) ID() string { s.mu.Lock(); defer s.mu.Unlock(); return s.id }

// scope is the crew scope that the session's process has, "" before it has one.
func (s *workSession) scope() string {
	w, _ := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if w != nil {
		if has := w.Crew().Scope; has != "" {
			s.has = has
		}
	}
	return s.has
}

// begin starts the session's process, under an id of its own.
func (s *workSession) begin(ctx context.Context) error {
	s.mu.Lock()
	if !s.fresh { // no process answers under it: it is over, and what is kept of it is its own
		s.id = sessionhost.NewID()
	}
	s.fresh = false
	id := s.id
	s.mu.Unlock()
	return s.start(ctx, id)
}

// beginWait is how long a window waits for its session's first process before it goes on without one.
const beginWait = 10 * time.Second

// first starts the session's process before the window shows, unless it runs already. An error is that this
// system can't have one: the window then goes on without a session, as AutoDoc did before there were any.
func (s *workSession) first(ctx context.Context) error {
	if sessionhost.Runs(ctx, s.stateDir, s.ID()) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, beginWait)
	defer cancel()
	return s.begin(ctx)
}

// attached is the attachment, made when there is none yet: the session's process is started when it
// doesn't run. One that ended is not made again: the window has left, or another has the session.
func (s *workSession) attached(ctx context.Context) (*sessionhost.Window, error) {
	for {
		w, err := s.attach(ctx)
		if !errors.Is(err, errAnother) {
			return w, err
		}
	}
}

// errAnother is an attachment to a session that this window has given up for another meanwhile.
var errAnother = errors.New("the window goes on in another session")

func (s *workSession) attach(ctx context.Context) (*sessionhost.Window, error) {
	s.attaching.Lock()
	defer s.attaching.Unlock()
	if w, err := s.now(); w != nil || err != nil {
		return w, err
	}
	take, id := s.takes(), s.ID()
	w, err := s.connect(ctx, id, take)
	if errors.Is(err, sessionhost.ErrBusy) && !take && s.takes() { // agreed to while this try was under way
		take = true
		w, err = s.connect(ctx, id, take)
	}
	if err != nil && s.ID() != id {
		return nil, errAnother
	}
	if err != nil && !attachRefused(err) && sessionhost.Runs(ctx, s.stateDir, id) {
		return nil, err // it is there, and doesn't answer as it should: it is tried again, with no other beside it
	}
	if err != nil && !attachRefused(err) {
		if err = s.begin(ctx); err == nil || errors.Is(err, sessionhost.ErrRuns) {
			id = s.ID()
			w, err = s.connect(ctx, id, take)
		}
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.why != nil { // it left meanwhile
		w.Leave()
		return nil, s.why
	}
	if s.id != id {
		w.Leave()
		return nil, errAnother
	}
	s.w, s.take, s.shells, s.agents = w, false, shellsOf(w), agentsOf(w)
	if s.joined != nil {
		go s.joined()
	}
	go func() {
		<-w.Done()
		if err := w.Err(); s.ended != nil && !errors.Is(err, sessionhost.ErrLeft) {
			s.ended(err)
		}
	}()
	return w, nil
}

// takes is whether the user agreed to take the session from the window that has it.
func (s *workSession) takes() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.take }

// leaving is how long a window that has just closed may still be the session's: its process hears of it a
// moment later, and a restart is quicker.
const leaving = 2 * time.Second

func (s *workSession) connect(ctx context.Context, id string, take bool) (*sessionhost.Window, error) {
	var more []sessionhost.WindowOption
	if s.edit != nil {
		more = append(more, sessionhost.Answers(s.edit))
	}
	for end := time.Now().Add(leaving); ; {
		w, err := sessionhost.Connect(ctx, s.stateDir, id, cmp.Or(s.product, agents.HostProduct), take, nil, more...)
		if !errors.Is(err, sessionhost.ErrBusy) || time.Now().After(end) {
			return w, err
		}
		select {
		// NOTE: can't announce: a window that is refused hears nothing more from the session
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return nil, err
		}
	}
}

// attachRefused is an answer of the session's process: it runs, and another start changes nothing.
func attachRefused(err error) bool {
	var p *sessionhost.ProtocolError
	return errors.Is(err, sessionhost.ErrBusy) || errors.Is(err, sessionhost.ErrProduct) || errors.Is(err, sessionhost.ErrEnding) || errors.As(err, &p)
}

// now is the attachment there is; both nil before the first.
func (s *workSession) now() (*sessionhost.Window, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.w != nil {
		if err := s.w.Err(); err != nil {
			s.w = nil
			if !errors.Is(err, sessionhost.ErrGone) { // a process that is gone may be started anew, and holds nothing
				s.why = err
			}
		}
	}
	return s.w, s.why
}

// leave lets the session go on without this window: the programs' terminals are closed afterwards,
// and end nothing.
func (s *workSession) leave() {
	s.mu.Lock()
	w := s.w
	s.w = nil
	if s.why == nil {
		s.why = sessionhost.ErrLeft
	}
	s.mu.Unlock()
	if w != nil {
		w.Leave()
	}
}

// call is a crew verb of the window's, done as the session's; ok is false for one that isn't.
func (s *workSession) call(ctx context.Context, verb string, params []any) (v any, err error, ok bool) {
	switch {
	case verb == "crew.claim":
		w, err := s.attached(ctx)
		if err != nil {
			return nil, err, true
		}
		ctx, cancel := context.WithTimeout(ctx, crewWait)
		defer cancel()
		c, err := w.WaitCrew(ctx)
		if err != nil {
			return nil, err, true
		}
		if c.State == sessionhost.CrewLost {
			return nil, &golibrpc.Error{Code: corecrew.CodeScopeBusy, Message: sessionhost.ErrCrewLost.Error()}, true
		}
		return map[string]any{"epoch": c.Epoch}, nil, true
	}
	w, err := s.now()
	return sessionhost.CrewCallAs(verb, params, func() sessionhost.Crew {
		if w == nil {
			return sessionhost.Crew{State: sessionhost.CrewAway}
		}
		return w.Crew()
	}, func(verb string, tail []any) (any, error) {
		switch {
		case err != nil:
			return nil, err
		case w == nil:
			return nil, sessionhost.ErrCrewAway
		}
		return w.CrewCall(ctx, verb, tail...)
	})
}

// run starts an agent's program in the session.
func (s *workSession) run(c pty.Cmd, p agents.HostedAgent, server agentserver.Plan) (terminal.TerminalProcess, error) {
	ctx, cancel := context.WithTimeout(context.Background(), crewWait)
	defer cancel()
	w, err := s.attached(ctx)
	if err != nil {
		return nil, err
	}
	editor := ""
	if at := w.EditorAddr(); at != "" { // the session's, which outlives this window's own
		c.Env, editor = sessionhost.InEditor(c.Env, at)
		s.handOver(editor)
	}
	if r := s.untabbed(p.Codename); len(r) > 0 { // attached only now, it runs there already: never a second one
		return r[0].Show()
	}
	if err := p.WriteEditorCredential(c.Env); err != nil {
		return nil, err
	}
	about, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return s.open(c, sessionhost.Plan{Label: p.Codename, Crew: p.Session.ID, About: string(about), Server: server, Editor: editor})
}

// handOver has token known at the session's address alone, also once its agent has ended and after the
// session's process has: this window's own socket takes it no more (Host.agentOf).
func (s *workSession) handOver(token string) {
	if token == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handed == nil {
		s.handed = map[string]bool{}
	}
	s.handed[token] = true
}

// handedOver is whether token is one that the session's process was given.
func (s *workSession) handedOver(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handed[token]
}

// open starts c in the session, as plan says it is.
func (s *workSession) open(c pty.Cmd, plan sessionhost.Plan) (terminal.TerminalProcess, error) {
	ctx, cancel := context.WithTimeout(context.Background(), crewWait)
	defer cancel()
	w, err := s.attached(ctx)
	if err != nil {
		return nil, err
	}
	plan.Path, plan.Args, plan.Env, plan.Dir, plan.Rows, plan.Cols = c.Path, c.Args, c.Env, c.Dir, max(c.Rows, 1), max(c.Cols, 1)
	m, err := w.Open(plan)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.ran = s.id
	s.mu.Unlock()
	return ours{m}, nil
}

// ours is a session's program as a tab of this window has it. When the session is another's its end here is
// no failure, which the tab would say: the program goes on.
type ours struct{ *sessionhost.Mirror }

func (o ours) Wait() (int, error) {
	code, err := o.Mirror.Wait()
	if errors.Is(err, sessionhost.ErrTaken) || errors.Is(err, sessionhost.ErrLeft) {
		err = nil
	}
	return code, err
}

// aboutShell is what a shell's terminal says of itself: no agent, and no more.
const aboutShell = "shell"

func shellsOf(w *sessionhost.Window) []runningShell {
	var out []runningShell
	for _, t := range w.Terminals() {
		if t.About == aboutShell && !t.Ended {
			out = append(out, runningShell{label: t.Label, show: func() terminal.TerminalProcess { return ours{w.Show(t.ID)} }})
		}
	}
	return out
}

// runningShells are the shells that ran when the window attached, each given out once.
func (s *workSession) runningShells() []runningShell {
	if w, _ := s.now(); w == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.shells
	s.shells = nil
	return out
}

// waitingShells is how many of them have no tab yet, and the attachment they are of: none without a live
// one, whose shells are another window's, or gone.
func (s *workSession) waitingShells() (*sessionhost.Window, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.w == nil || s.w.Err() != nil {
		return nil, 0
	}
	return s.w, len(s.shells)
}

// end has the session ended with this window.
func (s *workSession) end() { s.mu.Lock(); s.ending = true; s.mu.Unlock() }

func (s *workSession) ends() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.ending }

// untabbedNames are the agents that run and have no tab, by codename.
func (s *workSession) untabbedNames() (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.agents {
		out = append(out, a.Codename)
	}
	return out
}

// gone is why the session isn't this window's any more, nil while it is.
func (s *workSession) gone() error { _, err := s.now(); return err }

// sayNoSession tells the user why this window has no session, though it was to have one.
func (h *Host) sayNoSession() {
	if h.sessionNone != "" {
		h.p.Post(func() {
			h.notify(h.trf(h.plain("autodoc.crew.session_none", "autodoc.crew.session_none_plain"), h.sessionNone))
		})
	}
}

// goesOn is that the session goes on without this window, which left it or lost it.
func (s *workSession) goesOn() bool { _, err := s.now(); return err != nil }

// runShell starts a shell in the session, in the environment it would have here.
func (s *workSession) runShell(c pty.Cmd, label string) (terminal.TerminalProcess, error) {
	return s.open(c, sessionhost.Plan{Label: label, About: aboutShell})
}

func agentsOf(w *sessionhost.Window) []agents.RunningAgent {
	var out []agents.RunningAgent
	for _, t := range w.Terminals() {
		var p agents.HostedAgent
		if t.Ended || json.Unmarshal([]byte(t.About), &p) != nil || p.Codename == "" {
			continue
		}
		out = append(out, agents.RunningAgent{HostedAgent: p, Show: func() (terminal.TerminalProcess, error) { return ours{w.Show(t.ID)}, nil }})
	}
	return out
}

// untabbed gives up the agent of codename, when it runs in the session and has no tab.
func (s *workSession) untabbed(codename string) (out []agents.RunningAgent) {
	if w, _ := s.now(); w == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var rest []agents.RunningAgent
	for _, a := range s.agents {
		if a.Codename == codename {
			out = append(out, a)
		} else {
			rest = append(rest, a)
		}
	}
	s.agents = rest
	return out
}

// rejoin has show give the agents that have no tab theirs; show answers those it gave none. Each is in the
// list until it has its tab: a start of the same agent, off the loop, looks there meanwhile, and would
// start a second one if it found none.
func (s *workSession) rejoin(show func([]agents.RunningAgent) (left []agents.RunningAgent)) {
	if w, _ := s.now(); w == nil {
		return
	}
	s.mu.Lock()
	all := slices.Clone(s.agents)
	s.mu.Unlock()
	left := show(all)
	named := func(l []agents.RunningAgent, codename string) bool {
		return slices.ContainsFunc(l, func(a agents.RunningAgent) bool { return a.Codename == codename })
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents = slices.DeleteFunc(s.agents, func(a agents.RunningAgent) bool { return named(all, a.Codename) && !named(left, a.Codename) })
}

// sessionCore is a core whose crew calls are the session's.
type sessionCore struct {
	core
	s *workSession
}

func (c sessionCore) Call(ctx context.Context, verb string, params ...any) (any, error) {
	if v, err, ok := c.s.call(ctx, verb, params); ok {
		return v, err
	}
	return c.core.Call(ctx, verb, params...)
}

// SessionScope is the scope the crew host claims, and no other (tui/crew's sessionScoped).
func (c sessionCore) SessionScope() string { return c.s.scope() }

// SessionGoesOn is that this window doesn't have the session any more, whose agents go on.
func (c sessionCore) SessionGoesOn() bool { return c.s.goesOn() }

// SessionLost is the same: what this window is given of the session's from then on is another's.
func (c sessionCore) SessionLost() bool { return c.s.goesOn() }

// SessionSays says why the session isn't this window's, and reports whether it did or somebody else
// has: another window has it, which the user is asked about, once. On the loop.
func (c sessionCore) SessionSays(err error) bool {
	if errors.Is(err, sessionhost.ErrTaken) || errors.Is(err, sessionhost.ErrLeft) {
		return true // endedSession's to say
	}
	if !errors.Is(err, sessionhost.ErrBusy) {
		return false
	}
	c.s.mu.Lock()
	asked := c.s.asked
	c.s.asked = true
	c.s.mu.Unlock()
	if asked {
		return true
	}
	c.h.askSessionName(c.s.ID(), func(name string) { c.askToTake(name) })
	return true
}

// askToTake asks whether to take the session, called name, from the window that has it.
func (c sessionCore) askToTake(name string) {
	c.AskWhenFree(feature.Question{
		Title: c.Tr("autodoc.crew.session_busy_title"),
		Text:  c.Trf(c.h.plain("autodoc.crew.session_busy_text", "autodoc.crew.session_busy_text_plain"), name),
		Yes:   c.Tr("autodoc.crew.session_take"),
		No:    c.Tr("autodoc.crew.session_leave"),
		Still: func() bool { w, err := c.s.now(); return w == nil && err == nil }, // the other left meanwhile, and this one has it
		OnYes: func() {
			c.s.mu.Lock()
			c.s.take = true
			c.s.mu.Unlock()
			c.h.attachSession()
		},
		OnNo: func() {
			if c.h.crewless() && c.s.another() { // with a crew, the agents and the scope are the session's that was left
				c.h.attachSession()
			}
		},
	})
}

// another has this window go on in a new session, and leave the one it was to have to the window that has it;
// false when it has one.
func (s *workSession) another() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.w != nil || s.why != nil {
		return false
	}
	s.id, s.fresh, s.take, s.asked, s.from = sessionhost.NewID(), true, false, false, sessionFrom{}
	return true
}

// ownSession is whether id is the session that this window has: not one that another took from it.
func (h *Host) ownSession(id string) bool {
	return h.work != nil && id == h.work.ID() && h.work.gone() == nil
}

// quitSession quits, unsaved text settled: a session in which something runs is asked about first, and
// one in which nothing does ends with the window (docs/decisions/sessions.md#at-the-start-and-at-the-end).
// A window that can't ask, as it is told to end by the system, leaves its session live.
func (h *Host) quitSession() {
	if h.work == nil {
		h.p.Quit()
		return
	}
	w, _ := h.work.now()
	if w == nil { // it never had the session, or has it no more
		h.p.Quit()
		return
	}
	runs := h.runningInSession()
	if len(runs) == 0 {
		h.work.end()
		h.p.Quit()
		return
	}
	h.ask(feature.Question{
		Title: h.tr("autodoc.crew.session_quit_title"),
		Text:  h.trf("autodoc.crew.session_quit_text", strings.Join(runs, ", ")),
		Yes:   h.tr("autodoc.crew.session_quit_keep"),
		Other: h.tr("autodoc.crew.session_quit_end"),
		No:    h.tr("autodoc.crew.session_quit_cancel"),
		OnYes: h.p.Quit, YesFirst: true,
		OnOther: func() {
			h.work.end()
			h.p.Quit()
		},
	})
}

// quitOutside is quit as it is asked from outside the document: a window's close button, and in a
// terminal the too-small screen's Quit. That screen shows nothing else, so a question would wait unseen:
// a session in which something runs stays live.
func (h *Host) quitOutside() {
	if h.gui || h.work == nil {
		h.quit()
		return
	}
	h.guardAll(h.askBefore("quit"), func() {
		if w, _ := h.work.now(); w != nil && len(h.runningInSession()) == 0 {
			h.work.end()
		}
		h.p.Quit()
	})
}

// runningInSession names what runs in the session, as the user calls it: each agent by its name, and each
// terminal, those that have no tab here among them.
func (h *Host) runningInSession() []string {
	out := append(h.agents.RunningCodenames(), h.work.untabbedNames()...)
	for i, codename := range out {
		out[i] = h.agents.NameOf(codename)
	}
	_, waiting := h.work.waitingShells()
	shells := waiting + h.terminals.sessionShells()
	switch {
	case shells == 1:
		out = append(out, h.tr("autodoc.crew.session_one_terminal"))
	case shells > 1:
		out = append(out, h.trf("autodoc.crew.session_terminals", shells))
	}
	return out
}

// endWork ends the session that the user ended, once the loop is over: every program in it is hung up.
func (h *Host) endWork() {
	if h.work == nil || !h.work.ends() {
		return
	}
	if w, _ := h.work.now(); w != nil {
		w.End()
	}
}

// tellSession says where the session is now, and what to call it when it has no name yet: its
// workspace, or its project's folder, and the time. On the loop.
func (h *Host) tellSession() {
	if h.work == nil || !h.entered && h.sessionFolder() == "" {
		return
	}
	if w, _ := h.work.now(); w != nil {
		used := h.sessionUsed == h.work.ID()
		where, folder := h.ws, h.sessionFolder()
		f := sessionhost.Facts{Workspace: h.ws, WorkspaceUID: h.wsUID, Folder: folder, Used: used}
		if folder != "" {
			where = filepath.Base(folder)
			f.Workspace, f.WorkspaceUID = "", "" // the session is in its folder, whichever KB stands beside it
		}
		name := where + ", " + time.Now().Format("2 Jan 15:04")
		defer h.layOut() // the workspace is entered, maybe last of all
		f.Name = name
		w.Tell(f)
		if id := h.work.ID(); h.sessionNamed != id { // another process's is another session, with a name of its own
			h.sessionNamed, h.sessionName = id, ""
			h.learnSessionName(name)
		}
	}
}

// hasRun is whether this window started a program in the session it has.
func (s *workSession) hasRun() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ran != "" && s.ran == s.id
}

// sessionInUse is whether this window's session has something in it, or had: a file open, or a program.
func (h *Host) sessionInUse() bool {
	return h.work != nil && (h.sessionUsed == h.work.ID() || h.work.hasRun() || len(h.layout().Files) > 0 || len(h.runningInSession()) > 0)
}

// useSession says that the session is used: from then on the daemon knows it, and lists it.
func (h *Host) useSession() {
	if id := h.work.ID(); h.sessionUsed != id {
		h.sessionUsed = id
		h.tellSession()
	}
}

// joinedSession is each attach's, on the loop.
func (h *Host) joinedSession() {
	h.tellSession()
	h.rejoinAgents()
	if h.work.choose {
		h.work.choose = false
		h.sessionList.atStart()
	}
	h.reportLeft()
}

// reportLeft tells the daemon what the sessions that are gone had not told. A window without a crew has its
// session before it has a daemon, so it does that at each connection too.
func (h *Host) reportLeft() {
	core{h}.Go(func(ctx context.Context) any { return sessionhost.ReportLeft(ctx, h.work.stateDir, h.session) }, func(any) {})
}

// endedSession says that the session is this window's no more, on the loop.
func (h *Host) endedSession(err error) {
	if errors.Is(err, sessionhost.ErrTaken) {
		h.notify(h.trf(h.plain("autodoc.crew.session_taken", "autodoc.crew.session_taken_plain"), cmp.Or(h.sessionName, h.work.ID())))
		h.nameSession("") // the status line names this window's own
		return
	}
	h.notify(h.trf(h.plain("autodoc.crew.session_gone", "autodoc.crew.session_gone_plain"), cmp.Or(h.sessionName, h.work.ID())))
	h.attachSession() // its scope is free: a new process has it, with no agent in it yet
}

// crewless is whether this window has no crew: another program's, which runs no agents.
func (h *Host) crewless() bool { return h.product != nil }

// sessionFolder is the folder that this window's session is in: the project's; or, with none open, the one
// the session was in and that is gone.
func (h *Host) sessionFolder() string {
	if p := h.product.project(); p != "" {
		return p
	}
	return h.folderGone
}

// plain is id, a text that names the agents, or in a window without any the one that doesn't.
func (h *Host) plain(id, without string) string {
	if h.crewless() {
		return without
	}
	return id
}

// attachSession has the window attach to its session. The crew's claim does, in a window that has one; in
// another the window itself does, tried again as often as the claim is: also when another window has the
// session, which may leave it. It needs no daemon: the session's process is asked.
func (h *Host) attachSession() {
	if !h.crewless() {
		h.crew.Connected()
		return
	}
	if h.work == nil || h.attaching {
		return
	}
	h.attaching = true
	core{h}.Go(func(ctx context.Context) any {
		_, err := h.work.attached(ctx)
		return feature.Answered(true, err)
	}, func(v any) {
		h.attaching = false
		a, ok := v.(feature.AnswerOf[bool])
		switch {
		case !ok, h.work.goesOn(): // it panicked, which is said there; or the session was left, or taken
			return
		case a.Err() == nil:
			h.attachFails = false
			return
		}
		if h.work.takes() && errors.Is(a.Err(), sessionhost.ErrBusy) { // agreed to as this try ended
			h.attachSession()
			return
		}
		if !(sessionCore{core{h}, h.work}).SessionSays(a.Err()) && !h.attachFails { // once an outage
			h.attachFails = true
			h.failed(h.tr("autodoc.dialog.sessions.title"), a.Err())
		}
		core{h}.After(h.attachEvery, h.attachSession)
	})
}

// agentBase is the folder of the agents' folders for dir, as the agents read it.
func agentBase(dir string) string { return agents.AgentBase(nil, dir) }
