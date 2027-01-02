package agents

import (
	"errors"
	"fmt"

	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/golib/tui/widget/terminal"
)

// Agent messaging: how anything the user sends reaches one of the window's agents
// (docs/decisions/crew.md#the-users-own-sends): through the crew, as mail from `user`.
//
//   - The doorbell (crewDoorbell): the daemon rings the agent's CLI through that kind's own waker
//     (Claude's socket, agy's bridge, OpenCode's plugin, Codex's app-server).
//   - One that can't be rung, and reads its own mail, has the message waiting there.
//   - Any other has nothing: done hears ErrAgentNotSent, and the user has the text on the clipboard, to
//     paste where they see that it fits.
//
// NOTHING IS EVER TYPED INTO AN AGENT'S TERMINAL, and no Enter pressed there: what it shows can't be
// seen from here, and may be a question that the text or the Enter would answer
// (docs/decisions/crew.md#nothing-is-typed-into-an-agent).
//
// Every user-to-agent path sends through it: SendText (and the Lua autodoc.agents.send), HandTask
// (a todo's assignment, a candidate's audit). None of them chooses a mechanism.

// The kinds of AgentMessage: a plain message, or a request the agent answers (a task).
const (
	MessagePlain   = "message"
	MessageRequest = "request"
)

// AgentMessage is one message from the user to an agent: its kind, a subject (a request's), and its
// body.
type AgentMessage struct {
	Kind, Subject, Body string
}

// text is the message as the user would send it by hand: a request's subject heads its body.
func (m AgentMessage) text() string {
	if m.Subject == "" {
		return m.Body
	}
	return m.Subject + "\n" + m.Body
}

// ErrAgentNotSent is a message that has no way to its agent: it isn't in the crew, or can't read mail.
var ErrAgentNotSent = errors.New("not sent: it takes no mail from AutoDoc")

// ErrDoorbellNotSent is a doorbell that answered, for certain, that nothing was sent.
var ErrDoorbellNotSent = errors.New("the doorbell didn't ring")

// ErrHandedOver is a doorbell that didn't ring for a message that waits for its agent all the same
// (inbox.handed_over): it is sent no other way.
var ErrHandedOver = errors.New("the doorbell didn't ring: it waits in the agent's mail")

// sendMessage delivers m to the agent to through the window's one delivery: its doorbell, or its mail.
// An immediate error rejects it without calling done; accepted, done is called once on the UI loop: nil
// when the agent has it, rung or waiting in its mail, else why not. The user is told of one that only
// waits, and given the text of one that has no way (ErrAgentNotSent).
func (a *Agents) sendMessage(to feature.AgentRef, m AgentMessage, done func(error)) error {
	text := m.text()
	check := func() error {
		if text == "" || len(text) > terminal.TerminalInputLimit {
			return ErrAgentText
		}
		return nil
	}
	what := a.c.Tr("autodoc.text.agentinstances.this_text")
	if m.Kind == MessageRequest {
		what = a.c.Tr("autodoc.text.agentinstances.this_task")
	}
	waits := func() { a.c.Notify(a.c.Trf("autodoc.notice.agentmessaging.waits_in_its_mail", to.Codename)) }
	o := deliverOpts{present: m.Kind == MessageRequest}
	if a.Crew != nil {
		o.queue = func(finish func(error)) {
			a.Crew.QueueSend(to.Codename, m.Kind, m.Subject, m.Body, func(err error) {
				if err == nil {
					waits()
				}
				finish(err)
			})
		}
		o.ring = func(answer func(rang bool, err error)) {
			a.Crew.UserSend(to.Codename, m.Kind, m.Subject, m.Body, func(err error) {
				if errors.Is(err, ErrHandedOver) {
					waits()
					err = nil
				}
				answer(err == nil, err)
			})
		}
	}
	return a.deliver(to, check, what, o, func(err error) {
		switch {
		case !errors.Is(err, ErrAgentNotSent):
		case a.c.CopyText(text):
			a.c.Notify(a.c.Trf("autodoc.notice.agentmessaging.not_sent_copied", to.Codename))
		default:
			a.c.Notify(a.c.Trf("autodoc.notice.agentmessaging.not_sent", to.Codename, text))
		}
		if done != nil {
			done(err)
		}
	})
}

// TaskMessage is a task as a request: its title in the subject, its file, id and the instruction
// in the body.
func TaskMessage(task feature.TaskRef, instruction string) AgentMessage {
	return AgentMessage{Kind: MessageRequest, Subject: "Task: " + task.Title,
		Body: fmt.Sprintf("File: %s\nID: %s\nInstruction: %s", task.Path, task.ID, instruction)}
}
