package tui

import (
	"context"
	"errors"
	"testing"

	"slices"
	"strings"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/inbox"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
)

func claudeRig(t *testing.T) (*agents.Agents, *identityHost, *crewWindow, *agents.AgentInstance) {
	t.Helper()
	a, c, w := crewAgents(t, claudeOne)
	p, _ := a.Profile("cl")
	instance, err := a.StartInstance(p)
	if err != nil || !instance.State().Running {
		t.Fatalf("start: %v", err)
	}
	return a, c, w, instance
}

// started gives codename's live session an endpoint, as its SessionStart hook registers once
// Claude Code is past its startup.
func (d *crewDaemon) started(t *testing.T, codename string) {
	t.Helper()
	if err := d.mem.Write(context.Background(), func(tx crew.Tx) error {
		profiles, err := tx.ActiveProfiles()
		if err != nil {
			return err
		}
		for _, p := range profiles {
			if p.Codename != codename {
				continue
			}
			s, live, err := tx.LiveSession(p.ID)
			if err != nil || !live {
				return err
			}
			return tx.PutEndpoint(crew.Endpoint{Session: s.ID, Generation: 1, Kind: p.Kind})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A window that holds no crew scope (lost with its connection) can't mail its Claude: the user's send
// ends unsent, and the user has the text.
func TestAWindowWithNoScopeSendsItsClaudeNothing(t *testing.T) {
	a, c, w, _ := claudeRig(t)
	crewOf(a).Stopped() // the scope released, as a quit releases it; the agent still runs, its session the agents' record of it
	var heard []error
	if err := a.SendText(feature.AgentRef{Codename: "cl"}, "hello cl", func(err error) { heard = append(heard, err) }); err != nil {
		t.Fatal(err)
	}
	settleMessaging(c, w)
	if len(heard) != 1 || !errors.Is(heard[0], agents.ErrAgentNotSent) || !slices.Equal(c.copied, []string{"hello cl"}) {
		t.Fatalf("heard %v, copied %q: want the send ended unsent, no crew scope to mail it from, and the text the user's", heard, c.copied)
	}
}

// A crew Claude agent is past its startup once Claude Code ran its SessionStart hook, which
// registers its endpoint; before that it may be showing its folder-trust question, whose default
// is "No, exit". Its cells: claudeOne is crewAgents with one Claude agent, cl, started.
const claudeOne = `[{"name":"Claude","command":"one","kind":"claude","codename":"cl"}]`

// The user's own send to a Claude that hasn't started, when its doorbell can't ring, is mailed instead,
// never fired, so the agent's first receive once started gets it (the mutant: refused, the message gone).
func TestTheUsersSendToAClaudeThatHasntStartedWaitsAsMail(t *testing.T) {
	a, c, w, _ := claudeRig(t)
	var fired []bool
	w.inboxSend = func(p []any) (any, error) {
		fire, _ := p[len(p)-1].(bool)
		fired = append(fired, fire)
		if fire { // no endpoint: nothing to ring, nothing stored
			return nil, &golibrpc.Error{Code: inbox.CodeUnreachable, Message: "no endpoint"}
		}
		return map[string]any{"message": "m"}, nil
	}
	var heard []error
	if err := a.SendText(feature.AgentRef{Codename: "cl"}, "hello cl", func(err error) { heard = append(heard, err) }); err != nil {
		t.Fatal(err)
	}
	settleMessaging(c, w)
	if len(heard) != 1 || heard[0] != nil || !slices.Equal(fired, []bool{true, false}) {
		t.Fatalf("heard %v, inbox.send fired %v: want the doorbell, then the message mailed unfired, done once", heard, fired)
	}
}

// A crew Claude that exits before it started may have declined its folder-trust question: the user
// is told so, with its exit code. One that had started and exits is told nothing of the kind.
func TestAClaudeThatExitsBeforeItStartsIsToldWhy(t *testing.T) {
	a, c, w, instance := claudeRig(t)
	c.panel.exit(instance.State().Tab, 3)
	settleMessaging(c, w)
	declined := func() int {
		n := 0
		for _, note := range c.notes {
			if strings.Contains(note, "Claude") && strings.Contains(note, "3") && strings.Contains(note, "trust") {
				n++
			}
		}
		return n
	}
	if declined() != 1 {
		t.Fatalf("notices %q: want one that Claude exited (3) before it started, maybe declining its folder-trust question", c.notes)
	}

	p, _ := a.Profile("cl")
	again, err := a.StartInstance(p)
	if err != nil || !again.State().Running {
		t.Fatalf("the start again: %v", err)
	}
	w.d.started(t, "cl")
	c.panel.exit(again.State().Tab, 3)
	settleMessaging(c, w)
	if declined() != 1 {
		t.Fatalf("notices %q: a Claude that had started is told nothing of its folder-trust question", c.notes)
	}
}
