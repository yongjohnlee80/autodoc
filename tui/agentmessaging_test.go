package tui

import (
	"errors"
	"slices"
	"testing"

	"io"

	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/crew"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// messagingRig is crewAgents with agent one started: a window holding a crew scope, one agent
// running in it.
func messagingRig(t *testing.T) (*agents.Agents, *identityHost, *crewWindow) {
	t.Helper()
	a, c, w := crewAgents(t, oneTwo)
	p, _ := a.Profile("one")
	if instance, err := a.StartInstance(p); err != nil || !instance.State().Running {
		t.Fatalf("start: %v", err)
	}
	return a, c, w
}

// settleMessaging runs what the window and the crew host left for later: posted deliveries, the
// doorbell's asks again (settleRounds rounds of the crew host's timers).
func settleMessaging(c *identityHost, w *crewWindow) {
	for round := 0; ; round++ {
		c.drainPosts()
		c.fireAfters()
		if len(w.timers) == 0 || round == settleRounds {
			return
		}
		due := w.timers
		w.timers = nil
		for _, f := range due {
			f()
		}
	}
}

// A doorbell that rings: the message is mailed from the user through inbox.send with fire, to the
// agent's codename in the window's scope, kind and subject as sent; done hears nil once.
func TestAMessageRingsTheAgentsDoorbell(t *testing.T) {
	a, c, w := messagingRig(t)
	scope, epoch, _ := crewOf(a).Held()
	var got []any
	w.inboxSend = func(p []any) (any, error) { got = p; return map[string]any{"message": "m1"}, nil }
	var heard []error
	task := feature.TaskRef{Title: "Ship", Path: taskFile("/kb/.todo-list/in-progress/t1.md"), ID: "t1"}
	if err := a.HandTask(feature.AgentRef{Codename: "one"}, task, "Go.", func(err error) { heard = append(heard, err) }); err != nil {
		t.Fatal(err)
	}
	settleMessaging(c, w)
	if len(heard) != 1 || heard[0] != nil {
		t.Fatalf("done heard %v, want one nil", heard)
	}
	if len(got) != 9 || got[0] != scope || got[2] != epoch || func() bool { l, ok := got[3].([]any); return !ok || !slices.Equal(l, []any{"one"}) }() ||
		got[4] != "File: "+taskFile("/kb/.todo-list/in-progress/t1.md")+"\nID: t1\nInstruction: Go." || got[6] != agents.MessageRequest ||
		got[7] != "Task: Ship" || got[8] != true || got[5] == "" {
		t.Fatalf("inbox.send %v", got)
	}
}

// A stopped agent is started with the user's consent: a session just registered has no
// doorbell yet, so it is never rung (S1: the doorbell runs inside the one delivery).
func TestAStartedAgentIsNotRung(t *testing.T) {
	a, c, w := crewAgents(t, oneTwo)
	rang := false
	w.inboxSend = func([]any) (any, error) { rang = true; return map[string]any{"message": "m"}, nil }
	if err := a.SendText(feature.AgentRef{Codename: "two"}, "hi", func(error) {}); err != nil {
		t.Fatal(err)
	}
	if len(c.questions) != 1 {
		t.Fatalf("asked %d questions, want the consent to start two", len(c.questions))
	}
	c.questions[0].OnYes()
	settleMessaging(c, w)
	if rang {
		t.Fatal("an agent just started was rung")
	}
}

// settleRounds bounds settleMessaging's rounds of the crew host's timers: the doorbell's asks again
// need crew.UserSendTries of them, and the scope's renewal re-arms itself every round, so the timers
// never run out on their own.
const settleRounds = crew.UserSendTries + 2

// A doorbell whose outcome is unknown (a lost answer) may have rung: it is asked again with the same
// key, crew.UserSendTries times in all; done hears the failure. A later
// ask that answers rang ends it sent (the mutant: a fresh key per ask).
func TestAnUnknownDoorbellIsAskedAgain(t *testing.T) {
	a, c, w := messagingRig(t)
	var keys []string
	w.inboxSend = func(p []any) (any, error) { keys = append(keys, p[5].(string)); return nil, io.ErrUnexpectedEOF }
	var heard []error
	if err := a.SendText(feature.AgentRef{Codename: "one"}, "hello one", func(err error) { heard = append(heard, err) }); err != nil {
		t.Fatal(err)
	}
	settleMessaging(c, w)
	if len(keys) != crew.UserSendTries || keys[0] != keys[len(keys)-1] {
		t.Fatalf("asked with keys %q, want %d asks with one key", keys, crew.UserSendTries)
	}
	if len(heard) != 1 || !errors.Is(heard[0], io.ErrUnexpectedEOF) {
		t.Fatalf("done heard %v: want the failure", heard)
	}

	a, c, w = messagingRig(t)
	keys = nil
	w.inboxSend = func(p []any) (any, error) {
		keys = append(keys, p[5].(string))
		if len(keys) == 1 {
			return nil, io.ErrUnexpectedEOF
		}
		return map[string]any{"message": "m1"}, nil
	}
	heard = nil
	if err := a.SendText(feature.AgentRef{Codename: "one"}, "hello one", func(err error) { heard = append(heard, err) }); err != nil {
		t.Fatal(err)
	}
	settleMessaging(c, w)
	if len(keys) != 2 || keys[0] != keys[1] || len(heard) != 1 || heard[0] != nil {
		t.Fatalf("keys %q heard %v: want a second ask with the same key, rung", keys, heard)
	}
}
