//go:build unix

package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/server/rpc/msgpackrpc"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/core/crew/crewtest"
	"github.com/yongjohnlee80/autodoc/internal/agentserver"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/internal/usershell"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/golib/tui/decl/decltest"
	"github.com/yongjohnlee80/golib/tui/pty"
)

// toldEditor is a call of the page as an agent makes it: with what its own environment, written to file
// as it started, says of where the page is and who it is there.
func toldEditor(ctx context.Context, t *testing.T, file, verb string, params ...any) (map[string]any, error) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	at, token := "", ""
	for _, kv := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(kv, "AUTODOC_EDITOR="); ok {
			at = v
		}
		if v, ok := strings.CutPrefix(kv, "AUTODOC_EDITOR_TOKEN="); ok {
			token = v
		}
	}
	if at == "" || token == "" {
		t.Fatal("the agent was not told where the page is, or has no token")
	}
	cli, err := golibrpc.Dial(ctx, at, msgpackrpc.New(nil), golibrpc.ClientNetwork(ipc.Network), golibrpc.WithConnDialer(ipc.RPCDialer))
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	v, err := cli.Call(ctx, verb, append([]any{token}, params...)...)
	m, _ := v.(map[string]any)
	return m, err
}

// TestAnAgentReachesThePageOfTheNextWindow: an agent is told once where the page is, and by what it is
// known there. Both hold for the session's life: in the window that started it, with no window, which it
// is told, in the next, and in one that takes the session from that. A command that the user is asked about
// in a window that loses the session meanwhile never runs there.
func TestAnAgentReachesThePageOfTheNextWindow(t *testing.T) {
	heardDir, agentDir := t.TempDir(), agentsFolder(t)
	told, script := filepath.Join(heardDir, "environment"), filepath.Join(shellTempDir(t, "autodoc-told-agent-"), "told-agent")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nenv > '"+told+"'\nexec "+agentCall(hearingAgent(t, heardDir))+" \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	profiles := []agents.AgentProfile{{Name: "Scribe", Codename: "scribe", Command: agentCall(script, "scribe")}}
	m := crew.New(crewtest.NewMem(time.Now))
	sock := make(chan string, 1)
	session, _ := heldSession(t, sock)
	options := func() Options {
		s := seamsWithEnv(t, nil, "PATH="+programsPath())
		s.agentSetupRun = func(string, string, string, []string, []string) (crew.Setup, error) { return crew.Setup{}, nil }
		s.agentCommandCheck = func(usershell.Shell, string, []string) error { return nil }
		s.terminalCardArm = 0
		return Options{seams: s, work: session(), EditorDir: shortDir(t)} // each window's own: these windows are one process
	}
	works := func(where string) {
		t.Helper()
		got, err := toldEditor(t.Context(), t, told, "editor.workspace")
		if spawn, _ := got["spawn_workspace"].(map[string]any); err != nil || spawn["name"] != "kb" {
			t.Fatalf("%s: %v %v", where, got, err)
		}
	}
	d, one, _ := runSetupTUIOn(t, agentDir, profiles, "", nil, options(), map[string][]string{"kb": {"a.md", "a\n"}}, daemonOpts{crew: m, ids: true})
	sock <- d.sock
	one.waitWithin(t, "the scope", daemonWait, func() bool { _, _, ok := heldScope(one); return ok })
	onLoop(one, func() bool { _, err := one.h.agents.StartInstance(one.h.agents.Profiles()[0]); return err == nil })
	one.waitAgentStarted(t, "scribe")
	one.waitWithin(t, "its crew session", agentStartWait, func() bool { return len(liveAgents(t, m)) == 1 })
	works("in the window that started it")

	onLoop(one, func() bool { one.h.p.Quit(); return true })
	<-one.s.Quit()
	one.h.reg.Stopped()
	one.waitWithin(t, "word that no window is there", daemonWait, func() bool {
		_, err := toldEditor(t.Context(), t, told, "editor.workspace")
		var re *golibrpc.Error
		return errors.As(err, &re) && re.Code == -32099 && strings.Contains(re.Message, "no AutoDoc window")
	})

	next := func() *running {
		opt := options()
		opt.AgentDir, opt.ConfigPath = agentDir, agentConfig
		r := runTUI(t, NewSession(d.sock, nil), opt)
		r.connected(t)
		return r
	}
	runs := func(r *running) func() bool {
		return func() bool {
			return onLoop(r, func() bool { return len(r.h.agents.RunningCodenames()) == 1 })
		}
	}
	two := next()
	two.waitWithin(t, "its tab in the next window", agentStartWait, runs(two))
	works("in the next window")

	// the user is asked there about a command, and the session goes to another window before they answer
	ran := filepath.Join(shortDir(t), "ran")
	asked := make(chan error, 1)
	ask := func(r *running) {
		onLoop(r, func() bool {
			r.h.prefs.luaGrants = map[string]map[string]bool{"agent:scribe": {"terminal": true}}
			return true
		})
		go func() {
			_, err := toldEditor(t.Context(), t, told, "editor.terminal_run", "touch "+ran)
			asked <- err
		}()
		r.waitWithin(t, "the card", daemonWait, func() bool { return strings.Contains(r.s.String(), "touch "+ran) })
	}
	ask(two)
	three := next()
	three.waitWithin(t, "the question", daemonWait, func() bool { return strings.Contains(three.s.String(), "Take this session over?") })
	three.keys(t, decltest.Type("t")...)
	three.waitWithin(t, "its tab in the window that took it", agentStartWait, runs(three))
	select {
	case err := <-asked:
		if re := (*golibrpc.Error)(nil); !errors.As(err, &re) || re.Code != -32099 {
			t.Errorf("the call that waited: %v", err)
		}
	case <-time.After(daemonWait):
		t.Fatal("the call waits still, for a window that has the session no more")
	}
	onLoop(two, func() bool { two.h.asker.Accepted(); return true })
	two.waitWithin(t, "word that it did not run", daemonWait, func() bool { return two.noticed("stopped waiting") })
	if _, err := os.Stat(ran); err == nil {
		t.Error("a window that had lost the session ran the command")
	}
	works("in the window that took the session")
	ask(three)
	onLoop(three, func() bool { three.h.asker.Accepted(); return true })
	three.waitWithin(t, "the command run there", agentStartWait, func() bool { _, err := os.Stat(ran); return err == nil })
	if err := <-asked; err != nil {
		t.Errorf("the command that the user ran: %v", err)
	}
	if w, err := three.h.work.now(); err == nil {
		w.End()
	}
}

// TestAStartOfACodexAgentThatRunsLeavesItsToken: Codex's tools know the token by a file of the agent's
// folder. A start that is prepared, and then finds the agent running in the session, leaves that file as
// the agent reads it; one that goes ahead writes its own.
func TestAStartOfACodexAgentThatRunsLeavesItsToken(t *testing.T) {
	d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
	r := runTUI(t, NewSession(d.sock, nil), Options{EditorDir: shortDir(t)})
	r.connected(t)
	sock := make(chan string, 1)
	sock <- "/nowhere" // no daemon: the session is held all the same
	session, _ := heldSession(t, sock)
	cx := agents.HostedAgent{Codename: "cx", Dir: t.TempDir()}
	file := filepath.Join(cx.Dir, ".autodoc-editor-credential")
	start := func(s *workSession, script string) {
		t.Helper()
		s.edit = func(context.Context, string, string, []any) (any, error) { return "the page", nil }
		env := onLoop(r, func() []string {
			return r.h.agents.AgentEnv(feature.Workspace{Name: "kb"}, cx.Dir, agents.AgentProfile{Codename: "cx", Command: "codex"})
		})
		if _, err := s.run(pty.Cmd{Path: "/bin/sh", Args: []string{"-c", script}, Env: env, Dir: "/", Rows: 5, Cols: 20}, cx, agentserver.Plan{}); err != nil {
			t.Fatal(err)
		}
	}
	page := func(s *workSession) (any, error) {
		t.Helper()
		token, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		w, err := s.now()
		if err != nil {
			t.Fatal(err)
		}
		cli, err := golibrpc.Dial(t.Context(), w.EditorAddr(), msgpackrpc.New(nil), golibrpc.ClientNetwork(ipc.Network), golibrpc.WithConnDialer(ipc.RPCDialer))
		if err != nil {
			t.Fatal(err)
		}
		defer cli.Close()
		return cli.Call(t.Context(), "editor.workspace", string(token))
	}
	one, two := session(), session()
	start(one, "exec cat")
	if got, err := page(one); err != nil || got != "the page" {
		t.Fatalf("in the window that started it: %v %v", got, err)
	}
	was, _ := os.ReadFile(file)
	one.leave()
	start(two, "exec cat") // prepared, and attached only then
	w, err := two.now()
	if err != nil || len(w.Terminals()) != 1 {
		t.Fatalf("the agent was started again: %v", err)
	}
	if got, err := page(two); err != nil || got != "the page" {
		t.Errorf("the agent that ran has lost the page: %v %v", got, err)
	}
	cx.Codename = "another" // in the same folder, which has one agent at a time: its start goes ahead
	start(two, "exec cat")
	if now, _ := os.ReadFile(file); string(now) == string(was) {
		t.Error("a start that went ahead left the file of the one before")
	}
	if got, err := page(two); err != nil || got != "the page" {
		t.Errorf("the agent that was started: %v %v", got, err)
	}
	w.End()
}

// TestAnAgentIsKnownAtOneAddress: an agent of a session whose process serves the page is known there and
// not at the window's own socket, and nowhere once it has ended. With an older process, which serves none,
// the window's socket is the agent's.
func TestAnAgentIsKnownAtOneAddress(t *testing.T) {
	for name, page := range map[string]bool{"the session serves the page": true, "an older session": false} {
		t.Run(name, func(t *testing.T) {
			d := startDaemon(t, map[string][]string{"kb": {"a.md", "a\n"}})
			sock := make(chan string, 1)
			sock <- "/nowhere" // no daemon: the session is held all the same
			session, _ := heldSessionOf(t, sock, page)
			r := runTUI(t, NewSession(d.sock, nil), Options{work: session(), EditorDir: shortDir(t)})
			r.connected(t)
			told := filepath.Join(t.TempDir(), "environment")
			env := onLoop(r, func() []string {
				return r.h.agents.AgentEnv(feature.Workspace{Name: "kb"}, "", agents.AgentProfile{Codename: "scribe", Command: "scribe"})
			})
			if err := os.WriteFile(told, []byte(strings.Join(env, "\n")), 0o600); err != nil {
				t.Fatal(err)
			}
			atWindow := func() error { _, err := toldEditor(t.Context(), t, told, "editor.workspace"); return err }
			refused := func(err error) bool {
				var re *golibrpc.Error
				return errors.As(err, &re) && re.Code == codeEditorNotAgent
			}
			proc, err := r.h.work.run(pty.Cmd{Path: "/bin/sh", Args: []string{"-c", "exec cat"}, Env: env, Dir: "/", Rows: 5, Cols: 20},
				agents.HostedAgent{Codename: "scribe"}, agentserver.Plan{})
			if err != nil {
				t.Fatal(err)
			}
			w, err := r.h.work.now()
			if err != nil || w == nil {
				t.Fatalf("no session: %v", err)
			}
			defer w.End()
			if !page {
				if err := atWindow(); err != nil {
					t.Errorf("at the window's socket, with an older session: %v", err)
				}
				return
			}
			there := filepath.Join(t.TempDir(), "environment")
			moved, _ := sessionhost.InEditor(env, w.EditorAddr())
			if err := os.WriteFile(there, []byte(strings.Join(moved, "\n")), 0o600); err != nil {
				t.Fatal(err)
			}
			atSession := func() error { _, err := toldEditor(t.Context(), t, there, "editor.workspace"); return err }
			if err := atSession(); err != nil {
				t.Errorf("at the session's address: %v", err)
			}
			if err := atWindow(); !refused(err) {
				t.Errorf("at the window's socket, while it runs: %v", err)
			}
			_ = proc.Close()
			r.waitWithin(t, "the session to know it no more", agentStartWait, func() bool { return refused(atSession()) })
			if err := atWindow(); !refused(err) {
				t.Errorf("at the window's socket, once it has ended: %v", err)
			}
			w.End()
			r.waitWithin(t, "the session's end", agentStartWait, func() bool { now, _ := r.h.work.now(); return now != w })
			if err := atWindow(); !refused(err) {
				t.Errorf("at the window's socket, once the session has ended: %v", err)
			}
		})
	}
}
