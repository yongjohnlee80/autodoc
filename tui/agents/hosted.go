package agents

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

// HostProduct is what a session's process is told of whose windows may attach.
const HostProduct = "autodoc"

// HostedAgent is what the next window needs to know of an agent that runs in a session's own process
// (docs/decisions/sessions.md): kept there with its terminal, and never a secret. Context is a path.
type HostedAgent struct {
	Codename  string            `json:"codename"`
	Workspace feature.Workspace `json:"workspace"`
	Dir       string            `json:"dir"`
	Token     string            `json:"token"`
	Context   string            `json:"context,omitempty"`
	Session   CrewSession       `json:"session"`
}

// RunningAgent is one that runs already, and how to show it.
type RunningAgent struct {
	HostedAgent
	Show func() (terminal.TerminalProcess, error)
}

func hostedOf(i *AgentInstance) HostedAgent {
	return HostedAgent{Codename: i.profile.Codename, Workspace: i.workspace, Dir: i.dir, Token: i.token, Context: i.context, Session: i.registered}
}

// Rejoin gives each agent that runs in the session its tab again, on the loop, and answers those that
// got none. One whose profile is gone is left running and said: nobody but the user ends it.
func (a *Agents) Rejoin(running []RunningAgent) (left []RunningAgent) {
	if len(running) == 0 {
		return nil
	}
	panel, err := a.Runtime()
	if err != nil {
		a.c.Keep(err)
		return running
	}
	a.c.OpenDrawer("agent") // a tab starts nothing, and shows nothing, before its panel is there
	for _, r := range running {
		if a.stopping || a.instances[r.Codename] != nil {
			left = append(left, r)
			continue
		}
		var p AgentProfile
		for _, q := range a.Profiles() {
			if q.Codename == r.Codename {
				p = q
			}
		}
		if p.Codename == "" {
			a.c.Notify(a.c.Trf("autodoc.crew.rejoin_no_profile", r.Codename))
			left = append(left, r)
			continue
		}
		if err := a.rejoin(panel, r, p, false); err != nil {
			a.c.Keep(err)
			left = append(left, r)
		}
	}
	a.listAgents()
	return left
}

// rejoin gives r, which is p's, its tab. asked is that the user asked for this agent: its tab is shown at once,
// and one who goes on to another tab meanwhile stays there. At a window's start it is shown as it lands.
func (a *Agents) rejoin(panel feature.TerminalPanel, r RunningAgent, p AgentProfile, asked bool) error {
	crewed := r.Session.ID != ""
	instance := &AgentInstance{profile: p, workspace: r.Workspace, owner: panel, dir: r.Dir, token: r.Token, crewed: crewed,
		context: r.Context, registered: r.Session, show: r.Show}
	id, err := a.addTab(panel, instance, p)
	if err != nil {
		return err
	}
	instance.tab = id
	a.instances[p.Codename] = instance
	a.instanceOrder = append(a.instanceOrder, p.Codename)
	a.republishLaunch(instance)
	if asked {
		instance.shown = a.selectInstance(instance) == nil
	}
	a.start(panel, instance, func(err error) {
		if errors.Is(err, ErrAgentStale) {
			return
		}
		if err != nil { // its next start shows it still: the program runs, and a second one must not
			a.c.Notify(a.c.Trf("autodoc.crew.tab_not_shown", p.Name, err.Error()))
			return
		}
		instance.show = nil // from now on a start is one
		a.republishLaunch(instance)
		instance.session = r.Session
		if err := a.showLanded(instance); err != nil { // as one that was just started: its panel has the keys
			a.c.Notify(a.c.Trf("autodoc.crew.tab_not_shown", p.Name, err.Error()))
		}
	})
	return nil
}

// processRun is random, made once for each process: a session's agents are registered by several windows,
// one after another, under one epoch, where each registration's instance is its own.
var processRun = rand.Text()[:8]

// newToken names one start of an agent.
func newToken() string { return fmt.Sprintf("agent-%s-%d", processRun, agentIncarnation.Add(1)) }

// RunningCodenames are the agents whose program runs, or is being started, in the order of their tabs.
func (a *Agents) RunningCodenames() []string {
	var out []string
	for _, code := range a.instanceOrder {
		if i := a.instances[code]; i != nil && (i.running || i.starting) {
			out = append(out, code)
		}
	}
	return out
}

// NameOf is what the user calls the agent codename: what its tab says, or would say; its codename when no
// profile has it any more, or its name is empty.
func (a *Agents) NameOf(codename string) string {
	name := ""
	if i := a.instances[codename]; i != nil {
		name = a.tabLabel(i.profile)
	} else if p := slices.IndexFunc(a.Profiles(), func(p AgentProfile) bool { return p.Codename == codename }); p >= 0 {
		name = a.tabLabel(a.Profiles()[p])
	}
	return cmp.Or(strings.TrimSpace(name), codename)
}
