package agents

import (
	"slices"
	"strings"
	"testing"

	widgetcore "github.com/yongjohnlee80/golib/tui/widget/core"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

// agenttabs_test.go: the agents' strip — tabs named by codename, + offering the profiles, a tab's
// menu going to another tab, restarting or closing its agent (asking while it runs).

// menuRow is the row id of rows (or of a submenu's), and whether it is there.
func menuRow(rows []widgetcore.MenuItemModel, id string) (widgetcore.MenuItemModel, bool) {
	for _, row := range rows {
		if string(row.ID) == id {
			return row, true
		}
		if found, ok := menuRow(row.Children, id); ok {
			return found, true
		}
	}
	return widgetcore.MenuItemModel{}, false
}

// chooseRow runs the row id of rows, as the strip's menu does for tab.
func chooseRow(t *testing.T, rows []widgetcore.MenuItemModel, id string, tab terminal.TerminalTabID) {
	t.Helper()
	row, ok := menuRow(rows, id)
	if !ok {
		t.Fatalf("no row %s in %v", id, rowIDs(rows))
	}
	act, ok := row.Action.(terminal.TerminalTabsMenuAction)
	if !ok || act.Run == nil || !row.Enabled {
		t.Fatalf("row %s cannot be chosen (enabled %v)", id, row.Enabled)
	}
	act.Run(tab)
}

func rowIDs(rows []widgetcore.MenuItemModel) []string {
	var ids []string
	for _, row := range rows {
		ids = append(ids, string(row.ID))
		ids = append(ids, rowIDs(row.Children)...)
	}
	return ids
}

func TestAgentTabsSayTheAgentsNamesAndPlusOffersTheProfiles(t *testing.T) {
	a, c := modelAgents(t)
	one, _ := a.Profile("one")
	first, err := a.StartInstance(one)
	if err != nil {
		t.Fatal(err)
	}
	if tabs := c.panel.Tabs(); len(tabs) != 1 || tabs[0].Label != "One" {
		t.Fatalf("tabs %+v: want one, with the agent's name", tabs)
	}
	if c.panel.addMenu == nil || c.panel.tabMenu == nil {
		t.Fatal("the strip was given no menus")
	}
	rows := c.panel.addMenu()
	if got := rowIDs(rows); !slices.Equal(got, []string{"agents.add.one", "agents.add.two", "agents.add.profiles", "agents.profiles"}) {
		t.Fatalf("+ offers %v", got)
	}
	if row, _ := menuRow(rows, "agents.add.one"); row.Label != "One (one) ▶" {
		t.Errorf("a running profile's row is %q", row.Label)
	}
	// a stopped profile starts in a tab of its own; the first keeps running
	chooseRow(t, rows, "agents.add.two", "")
	second := a.instances["two"]
	if second == nil || !second.running || !first.running || len(c.panel.Tabs()) != 2 || c.panel.active != second.tab {
		t.Fatalf("+ two: instances %v, tabs %+v", a.instances, c.panel.Tabs())
	}
	// a running one is gone to, not started again
	chooseRow(t, c.panel.addMenu(), "agents.add.one", "")
	if len(c.panel.Tabs()) != 2 || c.panel.active != first.tab || a.selectedAgent != "one" {
		t.Fatalf("+ one: active %s (want %s), tabs %+v", c.panel.active, first.tab, c.panel.Tabs())
	}
	// Go to › on a tab's menu
	chooseRow(t, c.panel.tabMenu(first.tab), "tabs.goto."+string(second.tab), first.tab)
	if c.panel.active != second.tab || a.selectedAgent != "two" {
		t.Fatalf("Go to two: active %s, selected %s", c.panel.active, a.selectedAgent)
	}
}

// TestAnAgentIsNamedAsItsTabWouldSay: running or not, by its name; one that no profile has any more, by its codename.
func TestAnAgentIsNamedAsItsTabWouldSay(t *testing.T) {
	a, _ := modelAgents(t)
	one, _ := a.Profile("one")
	if _, err := a.StartInstance(one); err != nil {
		t.Fatal(err)
	}
	for codename, want := range map[string]string{"one": "One", "two": "Two", "gone-by-now": "gone-by-now"} {
		if got := a.NameOf(codename); got != want {
			t.Errorf("%s is called %q, want %q", codename, got, want)
		}
	}
}

func TestAgentTabMenuClosesAndRestartsAskingWhileItRuns(t *testing.T) {
	a, c := modelAgents(t)
	one, _ := a.Profile("one")
	two, _ := a.Profile("two")
	first, _ := a.StartInstance(one)
	if _, err := a.StartInstance(two); err != nil {
		t.Fatal(err)
	}
	rows := c.panel.tabMenu(first.tab)
	if got := rowIDs(rows); !slices.Contains(got, "agents.restart") || !slices.Contains(got, "agents.close") || !slices.Contains(got, "agents.profiles") {
		t.Fatalf("a tab's menu: %v", got)
	}

	// Close asks while the agent runs; only Yes closes it
	chooseRow(t, rows, "agents.close", first.tab)
	if len(c.questions) != 1 || a.instances["one"] != first || !first.running {
		t.Fatalf("Close of a running agent: %d questions, instance %v", len(c.questions), a.instances["one"])
	}
	c.questions[0].OnYes()
	if a.instances["one"] != nil || a.instances["two"] == nil {
		t.Fatalf("Close: instances %v", a.instances)
	}

	// Restart of a running agent asks, then starts it again in a new tab once the old is gone
	second := a.instances["two"]
	chooseRow(t, c.panel.tabMenu(second.tab), "agents.restart", second.tab)
	if len(c.questions) != 2 || a.instances["two"] != second {
		t.Fatalf("Restart of a running agent: %d questions", len(c.questions))
	}
	c.questions[1].OnYes()
	again := a.instances["two"]
	if again == nil || again == second || !again.running || again.tab == second.tab || again.token == second.token {
		t.Fatalf("Restart: %+v (old tab %s)", again, second.tab)
	}

	// Restart of a stopped one starts it in its own tab, without asking
	c.panel.exit(again.tab, 1)
	generation := again.generation
	chooseRow(t, c.panel.tabMenu(again.tab), "agents.restart", again.tab)
	if len(c.questions) != 2 || a.instances["two"] != again || !again.running || again.generation == generation {
		t.Fatalf("Restart of a stopped agent: %d questions, %+v", len(c.questions), again)
	}

	// Close of a stopped one closes without asking, and the panel's title says no agent
	c.panel.exit(again.tab, 1)
	chooseRow(t, c.panel.tabMenu(again.tab), "agents.close", again.tab)
	if len(c.questions) != 2 || a.instances["two"] != nil {
		t.Fatalf("Close of a stopped agent: %d questions, instance %v", len(c.questions), a.instances["two"])
	}
	c.panel.active = ""
	a.agentTabsChanged()
	if c.state["App.agentTitle"] != "agent" {
		t.Errorf("the title with no tab: %v", c.state["App.agentTitle"])
	}
}

// A tab's × is its agent's Close:
//   - a running agent is asked first, mid-turn or idle alike, since the window can't tell which, and
//     only Yes closes it;
//   - an agent that has exited closes at once;
//   - an agent already closing, and a tab with no agent behind it, have no Close: a request does
//     nothing. (A closing agent's tab is being removed, and golib draws no × on such a tab.)
//
// The mutant, named here: the × closing without the question.
func TestAnAgentTabsXIsItsClose(t *testing.T) {
	a, c := modelAgents(t)
	one, _ := a.Profile("one")
	two, _ := a.Profile("two")
	first, _ := a.StartInstance(one)
	second, err := a.StartInstance(two)
	if err != nil {
		t.Fatal(err)
	}

	// running: asked, and only Yes closes it
	a.CloseAgentTab(string(first.tab))
	if len(c.questions) != 1 || a.instances["one"] != first || !first.running {
		t.Fatalf("the × of a running agent: %d questions, instance %v", len(c.questions), a.instances["one"])
	}
	c.questions[0].OnYes()
	if a.instances["one"] != nil {
		t.Fatalf("Yes to the ×'s question left agent one: %v", a.instances["one"])
	}

	// exited: closed at once, unasked
	c.panel.exit(second.tab, 0)
	a.CloseAgentTab(string(second.tab))
	if len(c.questions) != 1 || a.instances["two"] != nil {
		t.Fatalf("the × of an exited agent: %d questions, instance %v", len(c.questions), a.instances["two"])
	}

	// closing: its removal held, a request doing nothing
	third, err := a.StartInstance(one)
	if err != nil {
		t.Fatal(err)
	}
	c.panel.removal = &modelRemoval{done: make(chan struct{})}
	a.CloseAgentTab(string(third.tab))
	c.questions[1].OnYes()
	if !third.closing {
		t.Fatal("the held removal didn't leave the agent closing")
	}
	asked := len(c.questions)
	a.CloseAgentTab(string(third.tab))
	if len(c.questions) != asked || a.instances["one"] != third {
		t.Fatalf("the × of a closing agent asked %d questions or changed it", len(c.questions)-asked)
	}

	// no agent behind it: the first agent's tab, still in the model panel once its agent is gone
	a.CloseAgentTab(string(first.tab))
	a.CloseAgentTab("no-such-tab")
	if len(c.questions) != asked {
		t.Fatalf("the × of a tab with no agent asked %d questions", len(c.questions)-asked)
	}
}

// The strip's x stops every agent in the panel and closes it, asking once while any runs, naming how
// many: No (the question left unanswered) keeps them all; with none running it closes at once.
func TestTheStripsXStopsEveryAgentAndClosesThePanelAskingOnce(t *testing.T) {
	a, c := modelAgents(t)
	one, _ := a.Profile("one")
	two, _ := a.Profile("two")
	for _, p := range []AgentProfile{one, two} {
		if _, err := a.StartInstance(p); err != nil {
			t.Fatal(err)
		}
	}
	a.StopAllAgents()
	if len(c.questions) != 1 || !strings.Contains(c.questions[0].Text, "2 agents") {
		t.Fatalf("x with two running: questions %+v", c.questions)
	}
	if a.instances["one"] == nil || a.instances["two"] == nil || len(c.closed) != 0 {
		t.Fatalf("unanswered, x stopped or closed something: instances %v, closed %v", a.instances, c.closed)
	}
	c.questions[0].OnYes()
	if a.instances["one"] != nil || a.instances["two"] != nil || !slices.Equal(c.closed, []string{"agent"}) {
		t.Fatalf("Yes: instances %v, closed %v; want none, the panel closed", a.instances, c.closed)
	}

	stopped, _ := a.StartInstance(one)
	c.panel.exit(stopped.tab, 0)
	c.closed = nil
	a.StopAllAgents()
	if len(c.questions) != 1 || a.instances["one"] != nil || !slices.Equal(c.closed, []string{"agent"}) {
		t.Fatalf("none running: %d questions, instance %v, closed %v; want no question, closed", len(c.questions), a.instances["one"], c.closed)
	}
}

// x's Yes ends a Restart under way: the agent whose old incarnation is still being retired starts no
// new one once the panel is closed. Unanswered, x keeps the restart, which starts the agent again.
func TestTheStripsXEndsARestartUnderWay(t *testing.T) {
	for _, yes := range []bool{false, true} {
		a, c := modelAgents(t)
		one, _ := a.Profile("one")
		two, _ := a.Profile("two")
		first, _ := a.StartInstance(one)
		if _, err := a.StartInstance(two); err != nil {
			t.Fatal(err)
		}
		held := &modelRemoval{done: make(chan struct{})}
		c.panel.removal = held
		chooseRow(t, c.panel.tabMenu(first.tab), "agents.restart", first.tab)
		c.questions[0].OnYes() // restarting: its old incarnation's retirement held
		if !first.closing || !first.restart {
			t.Fatalf("Restart: closing %v, restart %v; want both", first.closing, first.restart)
		}
		a.StopAllAgents()
		if len(c.questions) != 2 || !strings.Contains(c.questions[1].Text, "1 agents") {
			t.Fatalf("x with two still running: questions %+v", c.questions)
		}
		if yes {
			c.questions[1].OnYes()
		}
		close(held.done)
		if yes {
			c.settle(t, "the retirements", func() bool { return len(a.instances) == 0 })
			if !slices.Equal(c.closed, []string{"agent"}) {
				t.Errorf("Yes: closed %v, want the panel", c.closed)
			}
			continue
		}
		c.settle(t, "the restart", func() bool { again := a.instances["one"]; return again != nil && again != first && again.running })
		if a.instances["two"] == nil || len(c.closed) != 0 {
			t.Errorf("unanswered: two %v, closed %v; want two kept, nothing closed", a.instances["two"], c.closed)
		}
	}
}

// TestAnAgentsNameIsItsOwn: a new or a changed name that another agent has is refused, whatever its
// case and its spaces. Two that share one from before go on: each can be edited under it, and their
// tabs say the codename too. A script's name for a tab is the codename either way.
func TestAnAgentsNameIsItsOwn(t *testing.T) {
	a, c := modelAgents(t)
	refused := func(name, codename string) bool {
		_, ok := a.StoreAgentProfile(name, "sh", codename, "", "")
		return !ok
	}
	for _, name := range []string{"One", "one", "  ONE "} {
		if !refused(name, "three") {
			t.Errorf("a second %q was kept", name)
		}
	}
	if why, _ := c.state["App.agentFormError"].(string); !strings.Contains(why, "is the name of another agent (one)") {
		t.Errorf("the form says %q", why)
	}
	// With no codename typed, it is the name that is refused, and not the codename made from it.
	if !refused("One", "") {
		t.Error("a second One with no codename was kept")
	}
	if why, _ := c.state["App.agentFormError"].(string); !strings.Contains(why, "is the name of another agent") {
		t.Errorf("with no codename typed the form says %q", why)
	}
	if refused("Three", "three") {
		t.Error("a name of its own was refused")
	}

	a.editingAgent = "two"
	if !refused("One", "two") {
		t.Error("two was renamed to one's name")
	}
	a.editingAgent, a.editingAgentProfile = "", nil

	// An agent that runs keeps its name though its profile was renamed: its tab says it still.
	two, _ := a.Profile("two")
	if _, err := a.StartInstance(two); err != nil {
		t.Fatal(err)
	}
	a.editingAgent = "two"
	if refused("Second", "two") {
		t.Fatal("two was not renamed")
	}
	a.editingAgent, a.editingAgentProfile = "", nil
	if !refused("Two", "four") {
		t.Error("a name that a running agent's tab says was given to another")
	}
	if err := a.RemoveInstance("two"); err != nil {
		t.Fatal(err)
	}

	shared := []AgentProfile{{Name: "One", Command: "sh", Codename: "one"}, {Name: "one", Command: "sh", Codename: "other"}}
	a.keepAgents(shared, "one")
	a.editingAgent = "other"
	if _, ok := a.StoreAgentProfile("one", "bash", "other", "", ""); !ok {
		t.Error("one that shares its name from before can't be edited")
	}
	for _, code := range []string{"one", "other"} {
		p, _ := a.Profile(code)
		instance, err := a.StartInstance(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.TabCodename(instance.tab); got != code {
			t.Errorf("a script's name for %s's tab: %q", code, got)
		}
	}
	tabs := c.panel.Tabs() // two's is there until its process has gone
	if len(tabs) < 2 || tabs[len(tabs)-2].Label != "One (one)" || tabs[len(tabs)-1].Label != "one (other)" {
		t.Errorf("two of one name: %+v", tabs)
	}
}
