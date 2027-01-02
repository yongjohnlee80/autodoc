package agents

import (
	"github.com/yongjohnlee80/autodoc/tui/feature"
	widgetcore "github.com/yongjohnlee80/golib/tui/widget/core"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

// THE AGENTS' STRIP (feature/tabmenus.go): each agent's tab is named by its codename. + offers the
// profiles: a running one goes to its tab, a stopped one starts in one. A tab's menu goes to
// another tab, restarts or closes its agent (asking first while it runs), or opens the profiles.
// Closing the last tab leaves the panel open on its empty text.

// addRows are what + offers: every profile, then Profiles….
func (a *Agents) addRows() []widgetcore.MenuItemModel {
	var rows []widgetcore.MenuItemModel
	for _, p := range a.Profiles() {
		code, label := p.Codename, p.Name+" ("+p.Codename+")"
		if instance := a.instances[code]; instance != nil && instance.running {
			label += " ▶"
		}
		rows = append(rows, feature.TabMenuRow("agents.add."+code, label, func(terminal.TerminalTabID) {
			if p, ok := a.Profile(code); ok {
				a.useProfile(p)
			} else {
				a.c.Notify(a.c.Trf("autodoc.notice.agenttabs.the_agent_profile_is_gone_system_agent_profiles", code))
			}
		}))
	}
	if len(rows) > 0 {
		rows = append(rows, widgetcore.NewSeparator("agents.add.profiles"))
	}
	return append(rows, a.profilesRow())
}

// tabRows are tab id's menu: the panel's Layout ›, Go to ›, Restart and Close for its agent,
// Profiles….
func (a *Agents) TabRows(id terminal.TerminalTabID) []widgetcore.MenuItemModel {
	panel, err := a.Runtime()
	if err != nil {
		return nil
	}
	rows := append(feature.LayoutRows(a.c, "agent", feature.TabRowOf), feature.GoToRows(panel, func(tab terminal.TerminalTab) string { return tab.Label }, a.GoToTab))
	if instance := a.instanceOn(panel, id); instance != nil {
		code := instance.profile.Codename
		restart := feature.TabMenuRow("agents.restart", "Restart", func(terminal.TerminalTabID) { a.RestartAgent(code) })
		closing := feature.TabMenuRow("agents.close", "Close", func(terminal.TerminalTabID) { a.CloseAgent(code) })
		restart.Enabled, closing.Enabled = !instance.closing, !instance.closing
		rows = append(rows, restart, closing)
	}
	rows = append(rows, widgetcore.NewSeparator("agents.tab.profiles"), a.profilesRow())
	// Hide is SPC g's own toggle (agent.toggle): the panel closed, every agent running on
	return append(rows, feature.PanelRows(a.c, "agent", panel, id, a.ToggleAgent)...)
}

func (a *Agents) profilesRow() widgetcore.MenuItemModel {
	return feature.TabMenuRow("agents.profiles", "Profiles…", func(terminal.TerminalTabID) { a.OpenAgentProfiles() })
}

// instanceOn is the agent whose tab id is on panel, nil for none.
func (a *Agents) instanceOn(panel feature.TerminalPanel, id terminal.TerminalTabID) *AgentInstance {
	for _, instance := range a.instances {
		if instance.tab == id && instance.owner != nil && instance.owner.SameOwner(panel) {
			return instance
		}
	}
	return nil
}

// goToTab is Go to › on the strip: the agent's tab selected, as Use selects it.
func (a *Agents) GoToTab(id terminal.TerminalTabID) {
	panel, err := a.Runtime()
	if err != nil {
		return
	}
	if instance := a.instanceOn(panel, id); instance != nil {
		a.c.Keep(a.selectInstance(instance))
		return
	}
	a.c.Keep(panel.Select(id))
}

// restartAgent is Restart: a stopped agent starts again in its tab; a running one, once asked,
// closes, and its profile starts again in a new tab once the old process is gone. A stopped one
// whose command or workspace has changed since is closed and started afresh too, as a start in
// its old tab would be refused.
func (a *Agents) RestartAgent(code string) {
	a.syncInstances()
	instance := a.instances[code]
	if instance == nil || instance.closing {
		return
	}
	p, saved := a.Profile(code)
	if !saved {
		p = instance.profile
	}
	ws, _ := a.c.ActiveWorkspaceInfo()
	if !instance.running && instance.profile.sameLaunch(p) && instance.workspace.Name == ws.Name && instance.workspace.Root == ws.Root {
		a.startAgent(p)
		return
	}
	again := func() {
		if a.instances[code] != instance || instance.closing {
			return
		}
		instance.restart = true
		if err := a.RemoveInstance(code); err != nil {
			instance.restart = false
			a.c.Notify(a.c.Trf("autodoc.notice.agenttabs.the_agent_could_not_restart", err.Error()))
		}
	}
	if !instance.running {
		again()
		return
	}
	a.c.Ask(feature.Question{Title: a.c.Tr("autodoc.question.agenttabs.restart_the_agent"), Text: a.c.Trf("autodoc.question.agenttabs.restart_its_process_is_stopped_and_the_agent_sta", p.Name),
		Yes: a.c.Tr("autodoc.question.agenttabs.yes_restart_it"), OnYes: again})
}

// closeAgent is Close: the agent's tab closed, its process stopped; asked first while it runs.
func (a *Agents) CloseAgent(code string) {
	a.syncInstances()
	instance := a.instances[code]
	if instance == nil || instance.closing {
		return
	}
	closeIt := func() {
		if a.instances[code] != instance || instance.closing {
			return
		}
		if err := a.RemoveInstance(code); err != nil {
			a.c.Notify(a.c.Trf("autodoc.notice.agenttabs.the_agent_s_tab_could_not_close", err.Error()))
		}
	}
	if !instance.running {
		closeIt()
		return
	}
	a.c.Ask(feature.Question{Title: a.c.Tr("autodoc.question.agenttabs.close_the_agent"), Text: a.c.Trf("autodoc.question.agenttabs.close_its_process_is_stopped", instance.profile.Name),
		Yes: a.c.Tr("autodoc.question.agenttabs.yes_close_it"), OnYes: closeIt})
}

// CloseAgentTab is a tab's ×: its agent's Close, asked as the menu's is. Where the menu has no
// Close or a disabled one, a request does nothing: an agent already closing (its tab is being
// removed, so golib draws no × on it), and a tab with no agent behind it (only between panel.Add
// and the agent's registration, in one turn of the loop).
func (a *Agents) CloseAgentTab(id string) {
	panel, err := a.Runtime()
	if err != nil {
		return
	}
	a.syncInstances()
	if instance := a.instanceOn(panel, terminal.TerminalTabID(id)); instance != nil && !instance.closing {
		a.CloseAgent(instance.profile.Codename)
	}
}

// stopAllAgents is the strip's x: every agent in the panel stopped and its tab closed, then the panel
// closed; asked once while any of them runs. _ beside it is the panel's own hide, every agent kept.
func (a *Agents) StopAllAgents() {
	a.syncInstances()
	running := 0
	for _, instance := range a.instances {
		if instance.running && !instance.closing {
			running++
		}
	}
	stopAll := func() {
		for code, instance := range a.instances {
			// a Restart under way ends with the rest: its agent, already closing, starts no new one
			// in the panel closed; removeInstance leaves a closing one to close
			instance.restart = false
			if err := a.RemoveInstance(code); err != nil {
				a.c.Notify(a.c.Trf("autodoc.notice.agenttabs.the_agent_s_tab_could_not_close", err.Error()))
			}
		}
		a.c.CloseDrawer("agent")
	}
	if running == 0 {
		stopAll()
		return
	}
	a.c.Ask(feature.Question{Title: a.c.Tr("autodoc.question.agenttabs.stop_the_agents_and_close_the_panel"),
		Text: a.c.Trf("autodoc.question.agenttabs.stop_every_agent_running_here", running),
		Yes:  a.c.Tr("autodoc.question.agenttabs.yes_stop_them"), OnYes: stopAll})
}

// THE AGENTS' CARD — SPC a: the page to an agent (b, :agent-buffer), the selection or the
// clipboard (f, :agent-forward), the agent panel (g) and the profiles (G). b and f run agents.lua's
// commands by their ids, which a user's script of the same name replaces.

const AgentsCard = "agentsCard"

// Keys are SPC g and G, and SPC a with the card it opens.
func (*Agents) Keys() []feature.Key {
	return []feature.Key{
		{Card: feature.Leader, Seq: "g", Show: "g", Does: "AI agent", Run: "App.toggleAgent()", Group: feature.GroupAgents},
		{Card: feature.Leader, Seq: "Shift+G", Show: "G", Does: "agent profiles", Run: "App.openAgentProfiles()", Group: feature.GroupAgents},
		{Card: feature.Leader, Seq: "a", Show: "a", Does: "agents…", Opens: AgentsCard, Group: feature.GroupAgents},
		{Card: AgentsCard, Seq: "b", Show: "b", Does: "send the page to an agent", Run: `App.run("lua.agent-buffer")`},
		{Card: AgentsCard, Seq: "f", Show: "f", Does: "send the selection or the clipboard", Run: `App.run("lua.agent-forward")`},
		{Card: AgentsCard, Seq: "g", Show: "g", Does: "the agent panel", Run: "App.toggleAgent()"},
		{Card: AgentsCard, Seq: "Shift+G", Show: "G", Does: "agent profiles", Run: "App.openAgentProfiles()"},
	}
}

// Cards are the agents' card, Backspace returning to SPC's.
func (*Agents) Cards() []feature.Card {
	return []feature.Card{{ID: AgentsCard, View: "AgentsCard", Title: "SPC a — agents", Back: feature.Leader, Help: "THE AGENTS CARD (SPC a)"}}
}
