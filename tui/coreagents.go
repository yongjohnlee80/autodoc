package tui

import (
	"fmt"

	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/autodoc/tui/todos"
)

// THE CORE'S AGENTS: what a feature asks of the window's agents and its crew scope through its Core
// (todos' A, the commands): the host hands each to the agents (agentinstances.go) or the crew host
// (crewhost.go).

// The host's Core is held here to the two interfaces todos asks its Core for, by assertion, when A
// assigns (todos_assign.go): a method renamed or unexported on either side stops the build. The
// assertion alone would only fail, quietly, and A would list no other host's agent and assign with
// no scope.
var (
	_ todos.CrewPeers    = core{}
	_ todos.WindowScoped = core{}
)

// AgentEntries are the window's agents, as a picker lists them.
func (c core) AgentEntries() []feature.AgentEntry { return c.h.agents.AgentEntries() }

// WindowScope is the crew scope the window holds, "" for none (todos.WindowScoped).
func (c core) WindowScope() string {
	if c.h.crew == nil {
		return ""
	}
	scope, _, _ := c.h.crew.Held()
	return scope
}

// PeerAgents are the live crew agents of every other scope, for todos' A (todos.CrewPeers): none
// while the window holds no scope, since it couldn't send them anything.
func (c core) PeerAgents(then func([]feature.AgentEntry)) {
	if c.h.crew == nil {
		then(nil)
		return
	}
	c.h.crew.PeerAgents(then)
}

// SendTask sends another host's agent a task as the user's request (todos.CrewPeers).
func (c core) SendTask(codename, scope, subject, body, key string, then func(error)) {
	if c.h.crew == nil {
		then(fmt.Errorf("%w: the window holds no crew scope", agents.ErrDoorbellNotSent))
		return
	}
	c.h.crew.SendTask(codename, scope, subject, body, key, then)
}

// HandTask hands an agent a task.
func (c core) HandTask(to feature.AgentRef, task feature.TaskRef, instruction string, done func(error)) error {
	return c.h.agents.HandTask(to, task, instruction, done)
}

// SendText types text into an agent.
func (c core) SendText(to feature.AgentRef, text string, done func(error)) error {
	return c.h.agents.SendText(to, text, done)
}
