package crew

import (
	"errors"
	"slices"
	"strings"
	"testing"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	corecrew "github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/inbox"
	"github.com/yongjohnlee80/autodoc/core/mail"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// fallbackRig is messagingRig with the window taking part in the fallback: mail.fallbacks answers jobs from
// offer once, as an earlier daemon does, then nothing; every mail.fallback_done is kept in reported.
type fallbackRig struct {
	a        *agents.Agents
	c        *identityHost
	w        *crewWindow
	offer    []map[string]any
	reported [][]any
	polls    int
}

func newFallbackRig(t *testing.T, offer ...map[string]any) *fallbackRig {
	t.Helper()
	r := &fallbackRig{offer: offer}
	r.a, r.c, r.w = messagingRig(t)
	r.w.fallbacks = func([]any) (any, error) {
		r.polls++
		jobs := []any{}
		for _, j := range r.offer {
			jobs = append(jobs, j)
		}
		r.offer = nil
		return map[string]any{"jobs": jobs}, nil
	}
	r.w.fallbackDone = func(p []any) (any, error) { r.reported = append(r.reported, p); return map[string]any{}, nil }
	crewOf(r.a).tells = true
	return r
}

// start polls, as a claim does, and settles what it left.
func (r *fallbackRig) start() {
	crewOf(r.a).pollFallbacks(crewOf(r.a).gen)
	settleMessaging(r.c, r.w)
}

func job(id, kind, text string) map[string]any {
	return map[string]any{"id": id, "lease": "lease-" + id, "codename": "one", "kind": kind, "from": "two", "tries": int64(0), "text": text}
}

// TestAnEarlierDaemonsJobIsTheUsers: what an earlier daemon hands the window to type is the user's: that the
// mail waits, for an agent that reads it itself, with nothing of the notice meant for the agent; the text, for
// one that can't. It is reported under its lease as what nobody can tell, and the window asks on.
func TestAnEarlierDaemonsJobIsTheUsers(t *testing.T) {
	for _, c := range []struct{ kind, text, want string }{
		{corecrew.KindClaude, corecrew.WakeNoticeMCP, "one hasn't read the mail from two yet"},
		{corecrew.KindJunie, corecrew.WakeNotice, "one hasn't read the mail from two yet"},
		{"generic", "Mail from two.\nhello one", "hello one"},
	} {
		r := newFallbackRig(t, job("j1", c.kind, c.text))
		r.start()
		if len(r.w.notices) != 1 || !strings.Contains(r.w.notices[0], c.want) || c.kind != "generic" && strings.Contains(r.w.notices[0], "mail_receive") {
			t.Fatalf("%s: the user is told %q, want %q once", c.kind, r.w.notices, c.want)
		}
		if len(r.reported) != 1 || !slices.Equal(r.reported[0][3:], []any{"j1", "lease-j1", string(mail.FallbackUnknown)}) || r.polls < 2 {
			t.Fatalf("%s: reported %v, asked %d times; want it unknown, and another ask", c.kind, r.reported, r.polls)
		}
		if !crewOf(r.a).TookJob("j1") {
			t.Fatalf("%s: the feed would tell the user again", c.kind)
		}
	}
}

// TestAJobOfferedAgainIsToldOnce: a job whose report the daemon didn't take comes again when its lease
// lapses: it is reported again, and the user is told no second time.
func TestAJobOfferedAgainIsToldOnce(t *testing.T) {
	r := newFallbackRig(t, job("j1", "generic", "hello one"))
	r.start()
	r.offer = []map[string]any{job("j1", "generic", "hello one")}
	r.start()
	if len(r.w.notices) != 1 || len(r.reported) != 2 {
		t.Fatalf("told %q, reported %v; want one notice and two reports", r.w.notices, r.reported)
	}
}

// A send the daemon handed over (inbox.handed_over: it waits in the agent's mail) is asked once, and done
// hears nil (the mutant: asked again).
func TestAHandedOverSendIsDone(t *testing.T) {
	a, c, w := messagingRig(t)
	asks := 0
	w.inboxSend = func([]any) (any, error) {
		asks++
		return nil, &golibrpc.Error{Code: inbox.CodeHandedOver, Message: "it waits for the agent"}
	}
	var heard []error
	if err := a.SendText(feature.AgentRef{Codename: "one"}, "hello one", func(err error) { heard = append(heard, err) }); err != nil {
		t.Fatal(err)
	}
	settleMessaging(c, w)
	if asks != 1 || len(heard) != 1 || heard[0] != nil {
		t.Fatalf("asks %d, heard %v: want one ask, done nil", asks, heard)
	}
}

// A daemon before protocol 42 has no fallback: the window asks once and never again.
func TestAnOlderDaemonIsAskedForJobsOnce(t *testing.T) {
	a, c, w := messagingRig(t)
	crewOf(a).tells = true
	crewOf(a).pollFallbacks(crewOf(a).gen)
	settleMessaging(c, w)
	if n := calledTimes(w, "mail.fallbacks"); n != 1 {
		t.Fatalf("%d asks of an older daemon, want 1", n)
	}
}

// lostSession is the core of a window whose session another has now.
type lostSession struct{ crewCore }

func (lostSession) SessionScope() string   { return "autodoc:s" }
func (lostSession) SessionGoesOn() bool    { return true }
func (lostSession) SessionLost() bool      { return true }
func (lostSession) SessionSays(error) bool { return true }

// TestAWindowThatLostItsSessionTakesNoJob: whoever has the session tells its user.
func TestAWindowThatLostItsSessionTakesNoJob(t *testing.T) {
	r := newFallbackRig(t)
	h := crewOf(r.a)
	h.c = lostSession{h.c}
	h.takeJob(fallbackJob{ID: "j1", Lease: "l", Codename: "one", Kind: "generic", Text: "hello one"})
	settleMessaging(r.c, r.w)
	if h.TookJob("j1") || len(r.w.notices) != 0 || len(r.reported) != 0 {
		t.Errorf("taken %v, told %q, reported %v", h.TookJob("j1"), r.w.notices, r.reported)
	}
}

// TestAWindowWhoseScopeChangedHandsAsksNoMore: a refusal that says so ends its asking: the claim that
// follows begins anew. An answer that comes for an earlier claim is dropped, and what it offers with it; one
// that is offered to a window holding no scope is the user's, with nobody to report it to.
func TestAWindowWhoseScopeChangedHandsAsksNoMore(t *testing.T) {
	r := newFallbackRig(t)
	r.w.fallbacks = func([]any) (any, error) {
		r.polls++
		return nil, &golibrpc.Error{Code: corecrew.CodeStaleEpoch, Message: "stale"}
	}
	r.start()
	if r.polls != 1 {
		t.Errorf("asked %d times under a stale epoch, want once", r.polls)
	}

	r = newFallbackRig(t, job("j1", "generic", "hello one"))
	answer := r.w.fallbacks
	r.w.fallbacks = func(p []any) (any, error) {
		crewOf(r.a).gen++ // claimed again while the daemon answers
		return answer(p)
	}
	r.start()
	if r.polls != 1 || len(r.w.notices) != 0 || len(r.reported) != 0 {
		t.Errorf("asked %d times, told %q, reported %v; want an earlier claim's answer dropped", r.polls, r.w.notices, r.reported)
	}

	r = newFallbackRig(t)
	crewOf(r.a).scope = ""
	crewOf(r.a).takeJob(fallbackJob{ID: "j1", Lease: "l", Codename: "one", Kind: "generic", Text: "hello one"})
	settleMessaging(r.c, r.w)
	if len(r.w.notices) != 1 || len(r.reported) != 0 {
		t.Errorf("told %q, reported %v; want the text the user's, and no report", r.w.notices, r.reported)
	}
}

// TestWhatIsKnownOfAnAgentsStart: an agent has started only when the crew says what only its endpoint can
// make true: not when the crew can't be asked, doesn't list it, or lists another scope's of its name. And
// mail to no agent is refused for certain.
func TestWhatIsKnownOfAnAgentsStart(t *testing.T) {
	a, c, w := messagingRig(t)
	h := crewOf(a)
	scope, _, _ := h.Held()
	row := func(scope string, more map[string]any) []any {
		m := map[string]any{"scope": scope, "codename": "one"}
		for k, v := range more {
			m[k] = v
		}
		return []any{m}
	}
	for what, c2 := range map[string]struct {
		list func() (any, error)
		want bool
	}{
		"it can be woken":                   {func() (any, error) { return row(scope, map[string]any{"reachable": true}), nil }, true},
		"its wakes fail":                    {func() (any, error) { return row(scope, map[string]any{"why": corecrew.WhyWakesFailing + ": x"}), nil }, true},
		"it has no endpoint":                {func() (any, error) { return row(scope, map[string]any{"why": corecrew.WhyNoEndpoint}), nil }, false},
		"its host's lease lapsed":           {func() (any, error) { return row(scope, map[string]any{"why": corecrew.WhyHostGone}), nil }, false},
		"another scope's agent of its name": {func() (any, error) { return row("autodoc:other", map[string]any{"reachable": true}), nil }, false},
		"the crew can't be asked":           {func() (any, error) { return nil, &golibrpc.Error{Code: -32603, Message: "x"} }, false},
	} {
		w.crewList = c2.list
		var heard []bool
		h.StartedOf("one", func(started bool) { heard = append(heard, started) })
		settleMessaging(c, w)
		if !slices.Equal(heard, []bool{c2.want}) {
			t.Errorf("%s: started %v, want %v", what, heard, c2.want)
		}
	}
	h.StartedOf("", func(started bool) {
		if started {
			t.Error("no agent has started")
		}
	})
	refused := error(nil)
	h.QueueSend("", agents.MessagePlain, "", "x", func(err error) { refused = err })
	if !errors.Is(refused, agents.ErrDoorbellNotSent) {
		t.Errorf("mail to no agent: %v, want it refused for certain", refused)
	}
}
