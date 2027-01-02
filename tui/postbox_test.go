package tui

import (
	"slices"
	"strings"
	"sync"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/tui/agents"
)

// postbox is the crew scope of a whole-program cell whose daemon serves no crew: what the user sends an agent
// is kept as the agent would read it, its subject first. Its doorbell always rings, and its mail always takes
// a message. An agent started under it has a crew session, where its daemon gives workspaces ids.
type postbox struct {
	agents.CrewScope
	mu   sync.Mutex
	mail map[string][]string
}

// givePostbox puts a postbox in the place of r's crew scope.
func givePostbox(r *running) *postbox {
	b := &postbox{mail: map[string][]string{}}
	onLoop(r, func() bool {
		b.CrewScope = r.h.agents.Crew
		r.h.agents.Crew = b
		r.h.seams.agentSetupRun = func(string, string, string, []string, []string) (crew.Setup, error) { return crew.Setup{}, nil }
		return true
	})
	return b
}

func (*postbox) Held() (string, int64, bool) { return "autodoc:cell", 1, true }
func (*postbox) Register(codename, _ string, _ bool, _ crew.MailVia, _ int64, _, _ string, then func(agents.CrewSession, error)) {
	then(agents.CrewSession{ID: "s-" + codename}, nil)
}
func (*postbox) Publish(agents.CrewSession) (string, error) { return "a context file", nil }
func (*postbox) Exit(agents.CrewSession, string)            {}

func (b *postbox) post(to, subject, body string, then func(error)) {
	if subject != "" {
		body = subject + "\n" + body
	}
	b.mu.Lock()
	b.mail[to] = append(b.mail[to], body)
	b.mu.Unlock()
	then(nil)
}
func (b *postbox) UserSend(to, _, subject, body string, then func(error)) {
	b.post(to, subject, body, then)
}
func (b *postbox) QueueSend(to, _, subject, body string, then func(error)) {
	b.post(to, subject, body, then)
}

// of is the mail that agent to was sent, in order.
func (b *postbox) of(to string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.mail[to])
}

// lines is it all, line by line.
func (b *postbox) lines(to string) []string {
	var out []string
	for _, m := range b.of(to) {
		out = append(out, strings.Split(m, "\n")...)
	}
	return out
}
