package crew

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corecrew "github.com/yongjohnlee80/autodoc/core/crew"
)

// quarters is a session's process as a test plays it: the crew's rows, the jobs that are handed out,
// and what was typed and reported.
type quarters struct {
	mu       sync.Mutex
	row      map[string]any
	waits    []any // the inbox's attention
	more     bool  // the inbox's snapshot has another page
	inboxErr error
	jobs     []any
	noPaste  error
	did      []string
	hold     chan struct{} // when set, the paste waits for it
	pasting  chan struct{} // closed when a paste has begun
}

func (q *quarters) note(s string) { q.mu.Lock(); q.did = append(q.did, s); q.mu.Unlock() }
func (q *quarters) done() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.did)
}
func (q *quarters) StoreID() string       { return "store-1" }
func (q *quarters) DaemonAddress() string { return "/run/d.sock" }
func (q *quarters) Enter(string) error    { q.note("enter"); return nil }
func (q *quarters) Paste(codename, text string) error {
	if q.pasting != nil {
		close(q.pasting)
		<-q.hold
	}
	if q.noPaste == nil {
		q.note("paste " + codename + ": " + text)
	}
	return q.noPaste
}

func (q *quarters) Call(ctx context.Context, verb string, p ...any) (any, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	switch verb {
	case "crew.claim":
		return map[string]any{"epoch": int64(1)}, nil
	case "crew.renew":
		return map[string]any{}, nil
	case "crew.list":
		return []any{map[string]any{"scope": "autodoc:another", "codename": "junie", "prompts_reported": true}, q.row}, nil
	case "inbox.watch":
		snap := map[string]any{"attention": q.waits}
		if q.more {
			snap["next"] = "page-2"
		}
		return map[string]any{"snapshot": snap}, q.inboxErr
	case "mail.fallbacks":
		jobs := q.jobs
		q.jobs = nil
		if len(jobs) == 0 { // as the daemon does: it waits for one
			q.mu.Unlock()
			time.Sleep(2 * time.Millisecond)
			q.mu.Lock()
		}
		return map[string]any{"jobs": jobs}, nil
	case "mail.fallback_done":
		q.did = append(q.did, "reported "+p[5].(string))
		return map[string]any{}, nil
	}
	return nil, errors.New("no verb " + verb)
}

func (q *quarters) until(t *testing.T, what string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !slices.ContainsFunc(q.done(), func(s string) bool { return strings.HasPrefix(s, what) }); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s; it did %q", what, q.done())
		}
	}
}

func junie(more map[string]any) map[string]any {
	row := map[string]any{"scope": "autodoc:s", "codename": "junie", "kind": "junie"}
	for k, v := range more {
		row[k] = v
	}
	return row
}

func handedOut(id string) []any {
	return []any{map[string]any{"id": id, "lease": "l", "codename": "junie", "from": "gold", "text": "mail waits", "tries": int64(0)}}
}

// TestTheBackgroundTypesAsAWindowDoes: once, into an agent that takes a paste and has started; and Enter
// only when its prompts are reported and none is known to show. What isn't known is not entered.
func TestTheBackgroundTypesAsAWindowDoes(t *testing.T) {
	reported := map[string]any{"prompts_reported": true}
	paste, enter := "paste junie: mail waits", "enter"
	for name, c := range map[string]struct {
		q    *quarters
		want []string
	}{
		"its prompts are reported, and none shows": {&quarters{row: junie(reported)}, []string{paste, enter, "reported delivered"}},
		"another agent's prompt shows":             {&quarters{row: junie(reported), waits: []any{map[string]any{"codename": "gold"}}}, []string{paste, enter, "reported delivered"}},
		"its prompt shows":                         {&quarters{row: junie(reported), waits: []any{map[string]any{"codename": "junie"}}}, []string{paste, "reported typed_not_sent"}},
		"the inbox has more than was read":         {&quarters{row: junie(reported), more: true}, []string{paste, "reported typed_not_sent"}},
		"the inbox can't be read":                  {&quarters{row: junie(reported), inboxErr: errors.New("no")}, []string{paste, "reported typed_not_sent"}},
		"its prompts are not reported":             {&quarters{row: junie(nil)}, []string{paste, "reported typed_not_sent"}},
		"it takes no paste":                        {&quarters{row: junie(reported), noPaste: errors.New("no paste")}, []string{"reported unknown"}},
		"a Claude that may still be starting": {&quarters{row: junie(map[string]any{"kind": corecrew.KindClaude, "prompts_reported": true, "why": corecrew.WhyNoEndpoint})},
			[]string{"reported unknown"}},
		"a Claude that has started": {&quarters{row: junie(map[string]any{"kind": corecrew.KindClaude, "prompts_reported": true, "why": corecrew.WhyWakesFailing + ": x"})},
			[]string{paste, enter, "reported delivered"}},
	} {
		t.Run(name, func(t *testing.T) {
			c.q.jobs = handedOut("j1")
			ctx, cancel := context.WithCancel(t.Context())
			over := make(chan struct{})
			dir := t.TempDir()
			go func() { Background(ctx, c.q, "autodoc:s", dir); close(over) }()
			c.q.until(t, "reported")
			c.q.mu.Lock()
			c.q.jobs = nil
			c.q.mu.Unlock()
			cancel()
			select {
			case <-over:
			case <-time.After(10 * time.Second):
				t.Fatal("it goes on after its context")
			}
			if got := c.q.done(); !slices.Equal(got, c.want) {
				t.Errorf("it did %q, want %q", got, c.want)
			}
		})
	}
}

// TestAWindowComesWhileALineIsTyped: what was begun is done and reported, and nothing more is taken.
func TestAWindowComesWhileALineIsTyped(t *testing.T) {
	q := &quarters{row: junie(map[string]any{"prompts_reported": true}), jobs: handedOut("j1"), hold: make(chan struct{}), pasting: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	over := make(chan struct{})
	dir := t.TempDir()
	go func() { Background(ctx, q, "autodoc:s", dir); close(over) }()
	<-q.pasting
	q.mu.Lock()
	q.jobs = nil
	q.mu.Unlock()
	cancel()
	select {
	case <-over:
		t.Fatal("it left a line half typed")
	case <-time.After(20 * time.Millisecond):
	}
	q.mu.Lock()
	q.jobs = handedOut("j2")
	q.mu.Unlock()
	close(q.hold)
	select {
	case <-over:
	case <-time.After(10 * time.Second):
		t.Fatal("it goes on after its context")
	}
	if got := q.done(); !slices.Equal(got, []string{"paste junie: mail waits", "enter", "reported delivered"}) {
		t.Errorf("it did %q", got)
	}
}

// TestAJobThatAnotherBegan is typed by nobody else: what its record says is reported, and one that was
// only begun is unknown, since the agent lives on and may not have it.
func TestAJobThatAnotherBegan(t *testing.T) {
	for record, want := range map[string]string{fallbackTyping: "reported unknown", "delivered": "reported delivered", "typed_not_sent": "reported typed_not_sent"} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, ".crew-fallbacks"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".crew-fallbacks", "j1"), []byte(record), 0o600); err != nil {
			t.Fatal(err)
		}
		q := &quarters{row: junie(map[string]any{"prompts_reported": true}), jobs: handedOut("j1")}
		ctx, cancel := context.WithCancel(t.Context())
		over := make(chan struct{})
		go func() { Background(ctx, q, "autodoc:s", dir); close(over) }()
		q.until(t, "reported")
		cancel()
		<-over
		if got := q.done(); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: it did %q, want %q", record, got, want)
		}
	}
}
