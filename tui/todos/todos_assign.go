package todos

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"

	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/crew"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// ASSIGN — A in the todos panel hands the task under the cursor to one of AutoDoc's own agents, as
// AutoVim's A hands one to its auto-agents: a picker of AutoDoc's agents by codename, an optional
// Instructions: line (Esc cancels; empty is "Task assigned to you."), then todos.assign with the
// assignee autodoc:<codename>, and delivery through the agents feature's one HandTask. The store's
// assignment is the record and delivery a best-effort side effect: a task not delivered (a stopped
// agent left stopped, an agent gone) stays assigned, and the notice says how to deliver it again.
// AutoDoc's agents only: it holds no AutoVim agent list and makes no AutoVim call.

// AssignDefault is the instruction an empty Instructions: line gives, as AutoVim's A does. The
// host's assign cell (todos_assign_test.go) reads it from the instruction handed over.
const AssignDefault = "Task assigned to you."

// todoAssign is one A in progress: the task, the agent once the picker has chosen it, and the
// workspace it began in: HandTask delivers to the workspace in use, so an assign answered after a
// switch is handed to no one there.
type todoAssign struct {
	store *todoStore
	task  map[string]any
	agent feature.AgentEntry
	ws    feature.Ticket
}

// newAssignPick is the picker of AutoDoc's agents that A opens.
func newAssignPick(t *Todos) *feature.Pick[feature.AgentEntry] {
	p := NewAgentPick(t.c, "agentAssignPicker", "agentAssign", t.assignTo)
	p.Scope = feature.TicketWorkspace
	return p
}

// NewAgentPick is a picker of AutoDoc's agents, by name and codename, each previewed with what it
// runs: A's (todos_assign.go) and Audit…'s (candidate.go). Its sources are App.<name>Rows, Field,
// Status and Preview*.
func NewAgentPick(c feature.Core, dialog, name string, choose func(feature.AgentEntry)) *feature.Pick[feature.AgentEntry] {
	return &feature.Pick[feature.AgentEntry]{Core: c, Dialog: dialog, Name: name,
		List:   feature.NewRows(tuidecl.NewListModel("key", "agent", "state"), func(_ int, e feature.AgentEntry) feature.RowOf { return agentRowOf(c, e) }),
		Field:  "App." + name + "Field",
		Status: "App." + name + "Status", Noun: "agents",
		Match: func(e feature.AgentEntry) string { return e.Name + " " + e.Ref.Codename },
		Preview: func(e feature.AgentEntry) func(context.Context) feature.AnswerOf[feature.Pane] {
			pn := agentPane(c, e)
			return func(context.Context) feature.AnswerOf[feature.Pane] { return feature.AnswerOf[feature.Pane]{Value: pn} }
		},
		Choose: choose}
}

// agentRowOf is an agent's row, in c's language.
func agentRowOf(c feature.Core, e feature.AgentEntry) feature.RowOf {
	if e.Peer != nil { // another host's: keyed by its address, labelled by its project
		return feature.RowOf{"key": e.Ref.Codename + "@" + e.Peer.Scope, "agent": peerLabel(e), "state": runState(c, e)}
	}
	return feature.RowOf{"key": e.Ref.Codename, "agent": e.Name + "  (" + e.Ref.Codename + ")", "state": runState(c, e)}
}

// peerLabel is another host's agent as the user knows it: codename@project.
func peerLabel(e feature.AgentEntry) string { return e.Ref.Codename + "@" + e.Peer.Project }

func runState(c feature.Core, e feature.AgentEntry) string {
	if e.Peer != nil {
		if e.Peer.Reachable {
			return c.Tr("autodoc.text.todos_assign.peer_can_be_woken")
		}
		return c.Trf("autodoc.text.todos_assign.peer_cant_be_woken_now", e.Peer.Why)
	}
	if e.Running {
		return c.Tr("autodoc.text.todos_assign.running")
	}
	return c.Tr("autodoc.text.todos_assign.stopped")
}

// agentPane is an agent's preview: who it is, what it runs, and what A does to a stopped one, in c's
// language.
func agentPane(c feature.Core, e feature.AgentEntry) feature.Pane {
	var b strings.Builder
	if e.Peer != nil {
		fmt.Fprintf(&b, "## %s\n\n%s\n", peerLabel(e), c.Trf("autodoc.text.todos_assign.peer_pane", e.Peer.Scope, runState(c, e)))
		return feature.Pane{Title: peerLabel(e), Text: b.String()}
	}
	fmt.Fprintf(&b, "## %s\n\n%s\n", e.Name, c.Trf("autodoc.text.todos_assign.codename_assignee_command",
		e.Ref.Codename, crew.AssigneePrefix+e.Ref.Codename, e.Command, runState(c, e)))
	if !e.Running {
		b.WriteString("\n" + c.Tr("autodoc.text.todos_assign.not_running_you_ll_be_asked_to_start_it_and_the") + "\n")
	}
	if e.Orphan {
		b.WriteString("\n" + c.Tr("autodoc.text.todos_assign.its_profile_is_gone_it_takes_the_task_while_it_r") + "\n")
	}
	return feature.Pane{Title: e.Name, Text: b.String()}
}

// Assignable are the agents A lists: none closing (HandTask refuses one), and an orphan only while
// it runs (with its profile gone, a stopped one cannot be started). Audit… (candidate.go) lists
// the same.
func Assignable(entries []feature.AgentEntry) []feature.AgentEntry {
	var out []feature.AgentEntry
	for _, e := range entries {
		if !e.Closing && (!e.Orphan || e.Running) {
			out = append(out, e)
		}
	}
	return out
}

// assign is A: the task under the cursor, in a store taking writes here, offered to AutoDoc's
// agents in the picker. Off a task, or on a released store, it does nothing: the action row
// offers it only where it applies.
func (t *Todos) assign() {
	s, x := t.cursor()
	if x == nil || t.readOnly(s) {
		return
	}
	own := Assignable(t.c.AgentEntries())
	tk := t.c.Ticket(nil, feature.TicketWorkspace) // taken before the crew is asked: its answer may come late
	// the latest A opens the picker: an earlier one whose crew answers after it (another task's,
	// with a picker or an Instructions: line open for this one) is dropped, never put over it. tk
	// alone stays the assignment's: a later A must not make a confirmed one look undelivered.
	latest := t.c.Ticket(&t.assignSeq, feature.TicketWorkspace)
	open := func(agents []feature.AgentEntry) {
		if !latest.Current() {
			return // the workspace changed, or A was pressed again, while the crew answered
		}
		if len(agents) == 0 {
			t.c.Notify(t.c.Tr("autodoc.notice.todos_assign.todos_no_autodoc_agent_to_assign_to_add_one_in_t"))
			return
		}
		t.assigning = &todoAssign{store: s, task: x, ws: tk}
		t.assignPick.SetAll(agents)
		t.assignPick.Open()
	}
	p, ok := t.c.(CrewPeers)
	if !ok {
		open(own)
		return
	}
	// every other host's live agent too (item 17), read as A opens
	p.PeerAgents(func(peers []feature.AgentEntry) { open(append(own, peers...)) })
}

// assignTo is the agent chosen: the Instructions: line is asked for, emptied.
func (t *Todos) assignTo(e feature.AgentEntry) {
	if t.assigning == nil {
		return
	}
	t.assigning.agent = e
	name := e.Name
	if e.Peer != nil {
		name = peerLabel(e)
	}
	title := t.c.Trf("autodoc.text.todos_assign.assign_to", name)
	if t.follows { // a write names where it goes
		title = t.c.Trf("autodoc.text.todos_assign.assign_to_of", name, t.assigning.store.title())
	}
	t.c.Set("App.todoAssignTitle", title)
	t.c.Set("App.todoAssignText", "\x00") // moved away first, so an empty field twice still empties it
	t.c.Set("App.todoAssignText", "")
	t.c.Open("todoAssign")
}

// assignSet is the Instructions: line accepted: the task is assigned to the agent chosen, then
// handed to it. Esc closes the line without a call, so nothing is written.
func (t *Todos) assignSet(text string) {
	t.c.Close("todoAssign")
	a := t.assigning
	t.assigning = nil
	if a == nil || a.agent.Ref.Codename == "" {
		return
	}
	instruction := strings.TrimSpace(text)
	if instruction == "" {
		instruction = AssignDefault
	}
	assignee := crew.AssigneePrefix + a.agent.Ref.Codename
	if a.agent.Peer != nil {
		// another host's agent: its host's own form, the bare codename, so its panel shows it as its
		// agent's; the window's scope below makes every Neovim's notifier leave it to the window
		assignee = a.agent.Ref.Codename
	}
	s, x := a.store, a.task
	from := feature.Str(x, "status")
	scope := ""
	if w, ok := t.c.(WindowScoped); ok {
		scope = w.WindowScope()
	}
	if a.agent.Peer != nil && scope == "" {
		// the window lost its scope after the picker listed this agent. Its bare codename with no
		// scope is an assignment every Neovim's notifier takes for its own agent of that name, and
		// from no scope nothing can be sent to the one chosen: nothing is written
		t.c.Notify(t.c.Trf("autodoc.notice.todos_assign.todos_not_assigned_to_peer_no_crew_scope", peerLabel(a.agent)))
		return
	}
	params := []any{s.at, feature.Str(x, "id"), feature.Str(x, "rev"), assignee, instruction}
	if scope != "" { // a window's own: every window's assignment feed leaves this one to the hand-over below (crewtodos.go)
		params = append(params, scope)
	}
	t.write(s, "todos.assign", params, func(v any) {
		if !a.ws.Current() { // the assignment stands; another workspace's agent never hears of it
			t.c.Notify(t.c.Trf("autodoc.notice.todos_assign.todos_assigned_to_but_not_delivered_the_workspac", assignee))
			return
		}
		task := feature.AsMap(v)
		if to := feature.Str(task, "status"); to != "" && to != from && t.shows(s) { // an open task is in progress now (D1)
			t.followTask(task, to)
		}
		if a.agent.Peer != nil {
			t.sendToPeer(a, s, task, instruction)
			return
		}
		t.handOver(a, s, task, assignee, instruction)
	})
}

// sendToPeer sends another host's agent the task, as the assign wrote it, as the user's request:
// the user chose it here, in A (the one path that sends a Task: request to another scope; an
// assignment made anywhere else reaches only the window's own agents, forwarded: crewtodos.go). It
// is queued and woken as any mail, never typed into another host's terminal. The send's key is
// the Core's, one for each task handed over (CrewPeers), so two As on one task are two requests
// even when the task's file did not change between them. A send refused is told apart from one
// whose answer was lost: only the first is known not to have arrived.
func (t *Todos) sendToPeer(a *todoAssign, s *todoStore, task map[string]any, instruction string) {
	p, ok := t.c.(CrewPeers)
	if !ok {
		return
	}
	ref := feature.TaskRef{Title: feature.Str(task, "title"), Path: filepath.Join(s.path, filepath.FromSlash(feature.Str(task, "path"))), ID: feature.Str(task, "id")}
	m := agents.TaskMessage(ref, instruction)
	e := a.agent
	p.SendTask(e.Ref.Codename, e.Peer.Scope, m.Subject, m.Body, func(err error) {
		switch {
		case errors.Is(err, agents.ErrDoorbellNotSent): // refused for certain: nothing was stored
			t.c.Notify(t.c.Trf("autodoc.notice.todos_assign.todos_assigned_to_peer_not_sent", peerLabel(e), err.Error()))
		case err != nil: // an answer lost: it may be in the agent's inbox, and a second A would be a second request
			t.c.Notify(t.c.Trf("autodoc.notice.todos_assign.todos_assigned_to_peer_send_unknown", peerLabel(e), err.Error()))
		case !e.Peer.Reachable:
			t.c.Notify(t.c.Trf("autodoc.notice.todos_assign.todos_assigned_to_peer_queued", peerLabel(e), e.Peer.Why))
		default:
			t.c.Notify(t.c.Trf("autodoc.notice.todos_assign.todos_assigned_to_peer_sent", peerLabel(e)))
		}
	})
}

// CrewPeers is a Core whose window holds a crew scope and can hand a task to another host's agent:
// PeerAgents answers, on the loop, the live crew agents of every other scope (crew.list), and
// SendTask sends codename@scope the task as the user's request (inbox.send from the window's
// scope, never rung: queued and woken as any mail). Each SendTask is one send, keyed by the Core
// and asked again by that key when its answer is lost. then hears nil once it is stored, an error
// wrapping agents.ErrDoorbellNotSent when it was refused for certain, and any other error when
// its outcome is not known.
//
// It and WindowScoped are exported, methods and all, because the Core that satisfies them is the
// host's, in another package: an unexported method is a name only this package can declare, so
// no other package's type has it, and the assertion on t.c then fails without a word (A listed
// no other host's agent, and assigned with no scope). The host holds its Core to both where it
// declares the methods (tui/coreagents.go).
type CrewPeers interface {
	PeerAgents(then func([]feature.AgentEntry))
	SendTask(codename, scope, subject, body string, then func(error))
}

// WindowScoped is a Core that knows the window's crew scope ("" while it holds none): A assigns
// with it, so the window's assignment feed knows the assignment for one A hands over itself.
type WindowScoped interface{ WindowScope() string }

// handOver gives the task, as the assign wrote it, to the agent through HandTask. Its file is where
// the assign left it (in-progress/ once an open task is assigned), so the path is the answer's, not
// the row's.
func (t *Todos) handOver(a *todoAssign, s *todoStore, task map[string]any, assignee, instruction string) {
	ref := feature.TaskRef{Title: feature.Str(task, "title"), Path: filepath.Join(s.path, filepath.FromSlash(feature.Str(task, "path"))), ID: feature.Str(task, "id")}
	name := a.agent.Name
	done := func(err error) { t.handedOver(name, assignee, err) }
	if err := t.c.HandTask(feature.AgentRef{Codename: a.agent.Ref.Codename}, ref, instruction, done); err != nil {
		done(err)
	}
}

// handedOver says how the hand-over went. The assignment stands either way. Delivered, the task
// reached the agent through the window's agent messaging (agentmessaging.go): rung, or typed and
// sent (docs/decisions/todos.md#a-message-to-an-agent-is-sent-never-left-for-enter).
func (t *Todos) handedOver(name, assignee string, err error) {
	if err == nil {
		t.c.Notify(t.c.Trf("autodoc.notice.todos_assign.todos_assigned_to_sent", name))
		return
	}
	if errors.Is(err, agents.ErrAgentTypedNotSent) { // typed, left for the user's Enter (agentmessaging.go)
		t.c.Notify(t.c.Trf("autodoc.notice.todos_assign.todos_assigned_to_typed_into_its_input", name))
		return
	}
	if errors.Is(err, terminal.ErrTerminalPasteUnbracketed) {
		t.c.Notify(t.c.Trf("autodoc.notice.todos_assign.todos_assigned_to_its_program_takes_no_bracketed_paste", name))
		return
	}
	var e *agents.AgentElsewhere
	if errors.As(err, &e) { // running, in another workspace: neither rung nor typed
		t.c.Notify(t.c.Trf("autodoc.notice.todos_assign.todos_assigned_to_but_not_delivered_it_runs_in", name, e.Workspace, e.Why.Error()))
		return
	}
	why := err.Error()
	if errors.Is(err, agents.ErrAgentCancelled) {
		why = t.c.Tr("autodoc.notice.todos_assign.you_didn_t_start_it")
	}
	t.c.Notify(t.c.Trf("autodoc.notice.todos_assign.todos_assigned_to_but_not_delivered_start_the_ag", assignee, why))
}
