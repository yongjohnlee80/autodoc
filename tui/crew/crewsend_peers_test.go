package crew

import (
	"errors"
	"io"
	"slices"
	"testing"

	corecrew "github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/mail"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
)

// TestTheCrewHostListsOtherScopesLiveAgents (item 17): the window's crew host answers A's peer
// lookup from crew.list: each live agent of another scope, none of its own scope's; a crew.list
// that fails, or a window holding no scope, answers none.
func TestTheCrewHostListsOtherScopesLiveAgents(t *testing.T) {
	a, _, w := crewAgents(t, oneTwo)
	own, _, _ := crewOf(a).Held()
	w.crewList = func() (any, error) {
		return []any{
			map[string]any{"codename": "one", "scope": own, "presence": corecrew.PresenceLive, "reachable": true},
			map[string]any{"codename": "jarvis", "scope": "autovim:plugins", "presence": corecrew.PresenceLive, "reachable": true},
			map[string]any{"codename": "zen", "scope": "autovim:mcat", "presence": corecrew.PresenceLive, "why": "no_endpoint"},
		}, nil
	}
	var got []string
	crewOf(a).PeerAgents(func(peers []feature.AgentEntry) {
		for _, e := range peers {
			got = append(got, e.Ref.Codename+"@"+e.Peer.Scope)
		}
	})
	if !slices.Equal(got, []string{"jarvis@autovim:plugins", "zen@autovim:mcat"}) {
		t.Errorf("the host's peers %v, want the two other scopes' agents", got)
	}

	// a gateway as the only other scope's row: no one to hand a task to; beside a real agent no wake
	// reaches: that agent alone
	gateway := map[string]any{"codename": "gateway", "scope": "autovim:plugins", "kind": corecrew.KindHost, "presence": corecrew.PresenceLive, "why": corecrew.WhyHost}
	for _, x := range []struct {
		rows []any
		want []string
	}{
		{[]any{gateway}, nil},
		{[]any{gateway, map[string]any{"codename": "lector", "scope": "autovim:plugins", "kind": "codex", "presence": corecrew.PresenceLive, "why": "no_endpoint"}}, []string{"lector@autovim:plugins"}},
	} {
		w.crewList = func() (any, error) { return x.rows, nil }
		got = nil
		crewOf(a).PeerAgents(func(peers []feature.AgentEntry) {
			for _, e := range peers {
				got = append(got, e.Ref.Codename+"@"+e.Peer.Scope)
			}
		})
		if !slices.Equal(got, x.want) {
			t.Errorf("crew.list %v: the host's peers %v, want %v", x.rows, got, x.want)
		}
	}

	w.crewList = func() (any, error) { return nil, io.ErrUnexpectedEOF }
	asked := false
	crewOf(a).PeerAgents(func(peers []feature.AgentEntry) {
		asked = true
		if len(peers) != 0 {
			t.Errorf("a failed crew.list answered peers %v", peers)
		}
	})
	if !asked {
		t.Error("a failed crew.list never answered")
	}

	h := NewHost(&crewWindow{d: newCrewDaemonForHost()}, nil, t.TempDir(), HostHooks{}) // never connected: no scope
	asked = false
	h.PeerAgents(func(peers []feature.AgentEntry) { asked = len(peers) == 0 })
	if !asked {
		t.Error("a window holding no scope didn't answer no peers")
	}

	// Connected, but holding no scope (its claim lost): the crew would answer, and is never asked.
	crewOf(a).scope = ""
	listed := 0
	w.crewList = func() (any, error) {
		listed++
		return []any{map[string]any{"codename": "jarvis", "scope": "autovim:plugins", "presence": corecrew.PresenceLive}}, nil
	}
	asked = false
	crewOf(a).PeerAgents(func(peers []feature.AgentEntry) { asked = len(peers) == 0 })
	if !asked || listed != 0 {
		t.Errorf("a connected window holding no scope: answered none %v, crew.list asked %d times; want none, never asked", asked, listed)
	}
}

// TestTheCrewHostSendsAnotherHostsAgentATaskUnrung (item 17): the task goes to codename@scope from
// the window's scope, as the user's request, and never rung (fire false), so it is queued and woken
// as any mail. Each send has a key of its own, whatever the task: two tasks handed over are two
// sends. A send the daemon refuses for certain is heard as one that was not sent, after one ask. A
// window holding no scope sends nothing and says so.
func TestTheCrewHostSendsAnotherHostsAgentATaskUnrung(t *testing.T) {
	a, _, w := crewAgents(t, oneTwo)
	own, _, _ := crewOf(a).Held()
	var sent [][]any
	w.inboxSend = func(p []any) (any, error) {
		sent = append(sent, p)
		return map[string]any{}, nil
	}
	var heard []error
	hear := func(err error) { heard = append(heard, err) }
	crewOf(a).SendTask("jarvis", "autovim:plugins", "Task: t", "body", hear)
	if len(sent) != 1 || len(heard) != 1 || heard[0] != nil {
		t.Fatalf("sent %v, heard %v; want one send, answered ok", sent, heard)
	}
	p := sent[0]
	key, _ := p[5].(string)
	if p[0] != own || !slices.Equal(p[3].([]any), []any{"jarvis@autovim:plugins"}) || p[4] != "body" || key == "" ||
		p[6] != mail.KindRequest || p[7] != "Task: t" || p[8] != false {
		t.Errorf("inbox.send %v: want from %s to jarvis@autovim:plugins, the request with a key, unrung", p, own)
	}
	// the same task handed over again, word for word: another send, with another key
	crewOf(a).SendTask("jarvis", "autovim:plugins", "Task: t", "body", hear)
	if len(sent) != 2 || sent[1][5] == key || sent[1][5] == "" {
		t.Fatalf("a second hand-over of the same task was keyed %v after %q, want a key of its own", sent[len(sent)-1][5], key)
	}

	sent = nil
	w.inboxSend = func(p []any) (any, error) {
		sent = append(sent, p)
		return nil, &golibrpc.Error{Code: mail.CodeNoRecipient, Message: "no such agent"}
	}
	heard = nil
	crewOf(a).SendTask("ghost", "autovim:plugins", "Task: t", "body", hear)
	if len(sent) != 1 || len(heard) != 1 || !errors.Is(heard[0], agents.ErrDoorbellNotSent) {
		t.Errorf("a send refused for certain: asked %d times, heard %v; want one ask, heard as not sent", len(sent), heard)
	}

	h := NewHost(&crewWindow{d: newCrewDaemonForHost()}, nil, t.TempDir(), HostHooks{})
	heard = nil
	h.SendTask("jarvis", "autovim:plugins", "Task: t", "body", hear)
	if len(heard) != 1 || !errors.Is(heard[0], agents.ErrDoorbellNotSent) {
		t.Errorf("a window holding no scope heard %v, want a send it couldn't make", heard)
	}
}

// TestATaskSentWithItsAnswerLostIsAskedAgainByItsKey: a send whose answer is lost may have been
// stored, so it is asked again with the same key, which the daemon answers with the first send's
// own answer: stored once, and heard as sent. One whose every answer is lost is heard as an error
// that is not "not sent", after UserSendTries asks of the one key: its outcome is not known, and
// the caller must not say it failed. Nor is one whose first answer was lost and whose second ask
// is refused: the daemon checks who holds the scope before it looks the key up, so after a
// takeover the second ask is refused for a stale epoch though the first was stored. That is heard
// as unknown too, after those two asks and no more.
func TestATaskSentWithItsAnswerLostIsAskedAgainByItsKey(t *testing.T) {
	a, c, w := crewAgents(t, oneTwo)
	var keys []any
	lost := 1
	w.inboxSend = func(p []any) (any, error) {
		keys = append(keys, p[5])
		if lost > 0 {
			lost--
			return nil, io.ErrUnexpectedEOF
		}
		return map[string]any{}, nil
	}
	var heard []error
	hear := func(err error) { heard = append(heard, err) }
	crewOf(a).SendTask("jarvis", "autovim:plugins", "Task: t", "body", hear)
	settleMessaging(c, w)
	if len(keys) != 2 || keys[0] != keys[1] || keys[0] == "" || len(heard) != 1 || heard[0] != nil {
		t.Fatalf("one answer lost: asked with keys %v, heard %v; want two asks of one key, heard as sent", keys, heard)
	}

	keys, heard = nil, nil
	w.inboxSend = func(p []any) (any, error) {
		keys = append(keys, p[5])
		return nil, io.ErrUnexpectedEOF
	}
	crewOf(a).SendTask("jarvis", "autovim:plugins", "Task: t", "body", hear)
	settleMessaging(c, w)
	if len(keys) != UserSendTries || slices.ContainsFunc(keys, func(k any) bool { return k != keys[0] }) {
		t.Fatalf("every answer lost: asked with keys %v, want %d asks of one key", keys, UserSendTries)
	}
	if len(heard) != 1 || heard[0] == nil || errors.Is(heard[0], agents.ErrDoorbellNotSent) {
		t.Errorf("every answer lost: heard %v, want one error that does not say it was not sent", heard)
	}

	// an answer lost, then the scope taken over: the second ask is refused for its epoch
	keys, heard = nil, nil
	w.inboxSend = func(p []any) (any, error) {
		keys = append(keys, p[5])
		if len(keys) == 1 {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, &golibrpc.Error{Code: corecrew.CodeStaleEpoch, Message: "the scope has another owner"}
	}
	crewOf(a).SendTask("jarvis", "autovim:plugins", "Task: t", "body", hear)
	settleMessaging(c, w)
	if len(keys) != 2 || keys[0] != keys[1] {
		t.Fatalf("an answer lost, then a stale epoch: asked with keys %v, want two asks of one key and no third", keys)
	}
	if len(heard) != 1 || heard[0] == nil || errors.Is(heard[0], agents.ErrDoorbellNotSent) {
		t.Errorf("an answer lost, then a stale epoch: heard %v, want one error that does not say it was not sent", heard)
	}
}

// TestPeersOfAreOtherScopesLiveAgents (item 17): of crew.list's rows, A lists another scope's live
// or reconnecting agents, labelled by project (an AutoVim scope's name; another scope as it is), and
// never the window's own scope (its agents are A's own rows), an ended profile, the user or the
// daemon's own profile, or a host's own session (a gateway, which no task sent to it would reach
// an agent through).
func TestPeersOfAreOtherScopesLiveAgents(t *testing.T) {
	row := func(codename, scope, presence string, reachable bool, why string) any {
		return map[string]any{"codename": codename, "scope": scope, "presence": presence, "reachable": reachable, "why": why}
	}
	own := "autodoc:0123456789abcdef"
	got := peersOf([]any{
		row("scribe", own, "live", true, ""),
		row("jarvis", "autovim:plugins", "live", true, ""),
		row("lector", "autovim:plugins", "live", false, "no_endpoint"),
		row("vision", "autovim:plugins", "reconnecting", true, ""),
		row("ghost", "autovim:plugins", "ended", false, "ended"),
		row("user", "global", "live", true, ""),
		row("autodoc", "global", "live", true, ""),
		row("tifa", "autodoc:fedcba9876543210", "live", true, ""),
		// a host's own session (Neovim's gateway), live and reconnecting: it forwards its window's
		// mail and reads none, so it is never offered a task, while lector above, a real agent no
		// wake reaches, still is
		map[string]any{"codename": "gateway", "scope": "autovim:plugins", "kind": corecrew.KindHost, "presence": "live", "reachable": false, "why": corecrew.WhyHost},
		map[string]any{"codename": "gateway", "scope": "autovim:mcat", "kind": corecrew.KindHost, "presence": "reconnecting", "reachable": false, "why": corecrew.WhyHost},
	}, own)
	var names []string
	for _, e := range got {
		names = append(names, e.Ref.Codename+"@"+e.Peer.Project+"|"+e.Peer.Scope)
	}
	want := []string{"jarvis@plugins|autovim:plugins", "lector@plugins|autovim:plugins", "vision@plugins|autovim:plugins",
		"tifa@autodoc:fedcba9876543210|autodoc:fedcba9876543210"}
	if !slices.Equal(names, want) {
		t.Errorf("peers %v, want %v", names, want)
	}
	for _, e := range got {
		if e.Ref.Codename == "lector" && (e.Peer.Reachable || e.Peer.Why != "no_endpoint") {
			t.Errorf("lector %+v, want unreachable, no_endpoint", e.Peer)
		}
	}
}
