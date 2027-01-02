package agents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

// fakeScope is the window's crew scope as a cell plays it: what was sent through it, and what it answers.
type fakeScope struct {
	sent       []string // "rung to kind|subject|body", "mailed to …"
	ring, mail error    // what a doorbell, and mail queued, come to
	register   func()   // when set, a registration waits for the cell to call it
	hold       bool
}

func (*fakeScope) Held() (string, int64, bool) { return "autodoc:w", 1, true }
func (s *fakeScope) Register(codename, _ string, _ bool, _ crew.MailVia, _ int64, _, _ string, then func(CrewSession, error)) {
	answer := func() { then(CrewSession{ID: "s-" + codename}, nil) }
	if s.hold {
		s.register = answer
		return
	}
	answer()
}
func (*fakeScope) Publish(CrewSession) (string, error) { return "context", nil }
func (*fakeScope) Exit(CrewSession, string)            {}
func (*fakeScope) StartedOf(_ string, then func(bool)) { then(false) }
func (*fakeScope) WhenExited(_ string, fn func())      { fn() }
func (*fakeScope) Go(work func(context.Context) any, then func(any)) {
	then(work(context.Background()))
}
func (s *fakeScope) note(how, to, kind, subject, body string) {
	s.sent = append(s.sent, how+" "+to+" "+kind+"|"+subject+"|"+body)
}
func (s *fakeScope) QueueSend(to, kind, subject, body string, then func(error)) {
	s.note("mailed", to, kind, subject, body)
	then(s.mail)
}
func (s *fakeScope) UserSend(to, kind, subject, body string, then func(error)) {
	s.note("rung", to, kind, subject, body)
	then(s.ring)
}

// crewedAgents are two agents of a window that holds a crew scope: reader reads its own mail, one has no
// way to.
func crewedAgents(t *testing.T) (*Agents, *identityHost, *fakeScope) {
	t.Helper()
	c := newIdentityHost(`[{"name":"One","command":"one","codename":"one"},{"name":"Reader","command":"junie","codename":"reader"}]`)
	c.ws = feature.Workspace{ID: 1, Name: "kb", Root: t.TempDir()}
	a := testAgents(c, t.TempDir(), "")
	fakeSeamsOf(a).setupRun = func(string, string, string, []string, []string) (crew.Setup, error) { return crew.Setup{}, nil }
	s := &fakeScope{}
	a.Crew = s
	return a, c, s
}

func startOne(t *testing.T, a *Agents, c *identityHost, codename string) *AgentInstance {
	t.Helper()
	p, _ := a.Profile(codename)
	instance, err := a.StartInstance(p)
	if err != nil {
		t.Fatal(err)
	}
	c.drainPosts()
	c.fireAfters()
	if !instance.running {
		t.Fatalf("%s does not run", codename)
	}
	c.opened, c.panel.modes, c.notes = nil, nil, nil // what a delivery does is counted from here
	return instance
}

// outcome hears a delivery's done.
type outcome struct {
	calls int
	err   error
}

func (o *outcome) done(err error) { o.calls++; o.err = err }

var ship = feature.TaskRef{Title: "ship", ID: "t1"}

func shipTask() feature.TaskRef { ship.Path = taskFile("/tasks/ship.md"); return ship }

func shipBody() string { return "File: " + taskFile("/tasks/ship.md") + "\nID: t1\nInstruction: go" }

// TestAnAgentIsReachedByItsCrewMailAlone: what the user hands a running agent is mailed from them through
// its doorbell, once. One whose doorbell certainly didn't ring, or that waits all the same, has it in its
// mail, and the user is told; one that reads no mail has nothing, and the user has the text. A doorbell
// that may have rung is an end: it is never sent again. Each completes once, in a later turn.
func TestAnAgentIsReachedByItsCrewMailAlone(t *testing.T) {
	rung, mailed := "rung %s request|Task: ship|"+shipBody(), "mailed %s request|Task: ship|"+shipBody()
	for name, c := range map[string]struct {
		to         string
		ring, mail error
		sent       []string
		want       error
		note       string
	}{
		"rung":                               {to: "reader", sent: []string{rung}},
		"it waits in its mail":               {to: "reader", ring: ErrHandedOver, sent: []string{rung}, note: "reader has it in its mail"},
		"its doorbell certainly didn't ring": {to: "reader", ring: fmt.Errorf("%w: stale", ErrDoorbellNotSent), sent: []string{rung, mailed}, note: "reader has it in its mail"},
		"nor is it mailed":                   {to: "reader", ring: ErrDoorbellNotSent, mail: io.ErrClosedPipe, sent: []string{rung, mailed}, want: io.ErrClosedPipe},
		"its doorbell may have rung":         {to: "reader", ring: io.ErrUnexpectedEOF, sent: []string{rung}, want: io.ErrUnexpectedEOF},
		"rung, though it reads no mail":      {to: "one", sent: []string{rung}},
		"it reads no mail":                   {to: "one", ring: ErrDoorbellNotSent, sent: []string{rung}, want: ErrAgentNotSent, note: "AutoDoc can't reach one"},
	} {
		t.Run(name, func(t *testing.T) {
			a, h, s := crewedAgents(t)
			instance := startOne(t, a, h, c.to)
			s.ring, s.mail = c.ring, c.mail
			var o outcome
			if err := a.HandTask(feature.AgentRef{Codename: c.to}, shipTask(), "go", o.done); err != nil {
				t.Fatal(err)
			}
			if o.calls != 0 || len(s.sent) != 0 {
				t.Fatal("it ended within the call")
			}
			h.drainPosts()
			h.fireAfters()
			var want []string
			for _, w := range c.sent {
				want = append(want, fmt.Sprintf(w, c.to))
			}
			if o.calls != 1 || !errors.Is(o.err, c.want) || c.want == nil && o.err != nil || !slices.Equal(s.sent, want) {
				t.Fatalf("sent %q, done %d times with %v; want %q, and %v", s.sent, o.calls, o.err, want, c.want)
			}
			if front := slices.Equal(h.opened, []string{"agent"}) && h.panel.active == instance.tab && slices.Equal(h.panel.modes, []string{fmt.Sprintf("%s:%v", instance.tab, terminal.TerminalInput)}); front != (c.want == nil) {
				t.Errorf("brought forward: %q %q; want it only for a task the agent has", h.opened, h.panel.modes)
			}
			if said := strings.Join(h.notes, "\n"); !strings.Contains(said, c.note) || c.note == "" && said != "" || (c.want == ErrAgentNotSent) != slices.Equal(h.copied, []string{"Task: ship\n" + shipBody()}) {
				t.Errorf("the user is told %q, want %q", said, c.note)
			}
			a.Stopping()
			if o.calls != 1 {
				t.Error("done again at shutdown")
			}
		})
	}
}

// TestAWindowWithNoCrewReachesNobody: with no crew scope there is no mail: the agent has nothing, its
// panel stays where it is, and the user has the text, on the clipboard or, without one, in the notice.
func TestAWindowWithNoCrewReachesNobody(t *testing.T) {
	for _, running := range []bool{true, false} {
		a, c := modelAgents(t)
		c.noClipboard = !running
		if running {
			p, _ := a.Profile("one")
			if _, err := a.StartInstance(p); err != nil {
				t.Fatal(err)
			}
		}
		var o outcome
		if err := a.SendText(feature.AgentRef{Codename: "one"}, "draft", o.done); err != nil {
			t.Fatal(err)
		}
		if !running {
			c.questions[0].OnYes()
		}
		c.drainPosts()
		c.fireAfters()
		if o.calls != 1 || !errors.Is(o.err, ErrAgentNotSent) || len(c.panel.modes) != 0 || running != slices.Equal(c.copied, []string{"draft"}) || !running != slices.ContainsFunc(c.notes, func(n string) bool { return strings.Contains(n, "draft") }) {
			t.Fatalf("running %v: done %d times with %v, modes %q, notes %q; want it not sent, its text the user's", running, o.calls, o.err, c.panel.modes, c.notes)
		}
	}
}

// TestAnAgentJustStartedHasItAsMail: an agent that the send starts has no doorbell yet: the message waits
// until its crew session is registered and its process runs, and is then mailed, never rung. In the wait
// everything is checked again: an agent that exited, was started again, or whose panel was rebuilt is
// another than the one the message was for, and a window that closes ends it.
func TestAnAgentJustStartedHasItAsMail(t *testing.T) {
	for during, want := range map[string]error{"": nil, "exited": ErrAgentStale, "restarted": ErrAgentStale, "rebuilt": ErrAgentStale, "shutdown": ErrAgentShuttingDown, "never registered": ErrAgentStale} {
		t.Run("in the wait: "+during, func(t *testing.T) {
			a, c, s := crewedAgents(t)
			s.hold = true
			var o outcome
			if err := a.HandTask(feature.AgentRef{Codename: "reader"}, shipTask(), "go", o.done); err != nil {
				t.Fatal(err)
			}
			c.questions[0].OnYes()
			c.drainPosts()
			instance := a.instances["reader"]
			if instance == nil || s.register == nil || o.calls != 0 || len(s.sent) != 0 || !slices.Equal(c.delays, []time.Duration{agentReadyPoll}) {
				t.Fatalf("it does not wait: done %d times with %v, sent %q, waits %v", o.calls, o.err, s.sent, c.delays)
			}
			if during != "never registered" {
				s.register()
			}
			switch during {
			case "exited":
				c.panel.exit(instance.tab, 0)
			case "restarted":
				if err := c.panel.Start(instance.tab); err != nil {
					t.Fatal(err)
				}
			case "rebuilt":
				c.panel = &modelPanel{owner: c, next: 100}
			case "shutdown":
				a.Stopping()
			}
			c.fireAfters()
			mailed := []string{"mailed reader request|Task: ship|" + shipBody()}
			if want != nil {
				mailed = nil
			}
			if o.calls != 1 || !errors.Is(o.err, want) || want == nil && o.err != nil || !slices.Equal(s.sent, mailed) {
				t.Fatalf("sent %q, done %d times with %v; want %q, and %v", s.sent, o.calls, o.err, mailed, want)
			}
		})
	}
}
