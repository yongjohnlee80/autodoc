package sessionhost

import (
	"context"
	"errors"
	"math"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/server/rpc/msgpackrpc"
	"github.com/yongjohnlee80/golib/tui/pty"
)

// editorStage is a stage with an editor address, and agent calls there.
type editorStage struct{ *stage }

func newEditorStage(t *testing.T) editorStage { t.Helper(); return newEditorStageOf(t, Options{}) }

func newEditorStageOf(t *testing.T, o Options) editorStage {
	t.Helper()
	return editorStage{newStage(t, o, func(h *Host) {
		at := filepath.Join(t.TempDir(), "e")
		ln, err := net.Listen("unix", at)
		if err != nil {
			t.Fatal(err)
		}
		h.ServeEditor(ln, at)
	})}
}

func (s editorStage) attach(takeover bool, edit EditFunc) *Window {
	s.t.Helper()
	var more []WindowOption
	if edit != nil {
		more = append(more, Answers(edit))
	}
	w, err := Attach(s.dial(), "autodoc", takeover, nil, more...)
	if err != nil {
		s.t.Fatal(err)
	}
	return w
}

// agent starts one called name that has token.
func (s editorStage) agent(w *Window, name, token string) (*Mirror, *play) {
	s.t.Helper()
	m, err := w.Open(Plan{Label: name, Path: "agent", Rows: 6, Cols: 30, Editor: token})
	if err != nil {
		s.t.Fatal(err)
	}
	return m, <-s.plays
}

func (s editorStage) call(ctx context.Context, token, verb string, params ...any) (any, error) {
	s.t.Helper()
	cli, err := rpc.Dial(ctx, s.h.editorAt, msgpackrpc.New(nil), rpc.ClientNetwork("unix"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer cli.Close()
	return cli.Call(ctx, verb, append([]any{token}, params...)...)
}

func refusedAs(err error, code int64, text string) bool {
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == code && strings.Contains(re.Message, text)
}

// says answers each call with who asked and what.
func says(as string) EditFunc {
	return func(_ context.Context, agent, verb string, params []any) (any, error) {
		return map[string]any{"window": as, "agent": agent, "verb": verb, "params": params}, nil
	}
}

// TestAnAgentIsKnownByItsTokenInEveryWindow: whichever window is attached answers, and is told the
// agent's name; with none the agent hears that. A token that is no agent's, or that of one that has ended,
// reaches no window.
func TestAnAgentIsKnownByItsTokenInEveryWindow(t *testing.T) {
	s := newEditorStage(t)
	ctx := t.Context()
	w := s.attach(false, says("one"))
	if w.EditorAddr() != s.h.editorAt {
		t.Fatalf("the window is told %q", w.EditorAddr())
	}
	_, scribe := s.agent(w, "scribe", "secret-1")
	s.agent(w, "critic", "secret-2")
	s.agent(w, "a shell", "")

	got, err := s.call(ctx, "secret-1", "editor.find", "word", 3, map[string]any{"ignore_case": true})
	want := map[string]any{"window": "one", "agent": "scribe", "verb": "editor.find", "params": []any{"word", int64(3), map[string]any{"ignore_case": true}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v %v, want %#v", got, err, want)
	}
	if got, err := s.call(ctx, "secret-2", "editor.read"); err != nil || got.(map[string]any)["agent"] != "critic" {
		t.Errorf("the other agent's: %v %v", got, err)
	}
	for _, token := range []string{"", "scribe", "a shell", "secret-3"} {
		if _, err := s.call(ctx, token, "editor.read"); !refusedAs(err, rpc.CodeAccessDenied, "not the token") || strings.Contains(err.Error(), "secret") {
			t.Errorf("token %q: %v", token, err)
		}
	}
	if _, err := s.call(ctx, "secret-1", "editor.find", math.NaN()); !refusedAs(err, rpc.CodeInvalidParams, "") {
		t.Errorf("params that are no JSON: %v", err)
	}

	for what, param := range map[string]any{"bytes": []byte("a"), "no UTF-8": "a\xff", "deep in": map[string]any{"a": []any{"\xff"}}, "too much": strings.Repeat("a", maxEditParams)} {
		if got, err := s.call(ctx, "secret-1", "editor.insert", 1, 1, param); !refusedAs(err, rpc.CodeInvalidParams, "the params") {
			t.Errorf("%s: %v %v", what, got, err)
		}
	}

	w.Leave()
	s.until("no window", func() bool {
		_, err := s.call(ctx, "secret-1", "editor.read")
		return refusedAs(err, CodeNoWindow, "no AutoDoc window")
	})
	w = s.attach(false, says("two"))
	if got, err := s.call(ctx, "secret-1", "editor.read"); err != nil || got.(map[string]any)["window"] != "two" {
		t.Errorf("in the next window: %v %v", got, err)
	}
	scribe.exit(0)
	s.until("the ended agent is known no more", func() bool {
		_, err := s.call(ctx, "secret-1", "editor.read")
		return refusedAs(err, rpc.CodeAccessDenied, "not the token")
	})

	// a window of an older version attaches as it did, and says nothing of the page
	w.Leave()
	s.until("it left", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return s.h.at == nil })
	s.attach(false, nil)
	if _, err := s.call(ctx, "secret-2", "editor.read"); !refusedAs(err, CodeNoWindow, "older version") {
		t.Errorf("in an older window: %v", err)
	}
}

// TestAnAgentIsKnownAsItStarts: its program, or a server of its, may call before the start is over. A start
// that failed leaves no token behind, and one whose window lost the session reaches no other window.
func TestAnAgentIsKnownAsItStarts(t *testing.T) {
	type answer struct {
		got any
		err error
	}
	early := make(chan answer, 1) // what the call in the middle of the start heard; Open may return before it
	var s editorStage
	s = newEditorStageOf(t, Options{start: func(c pty.Cmd) (program, error) {
		if c.Path == "taken" {
			s.attach(true, says("two"))
		}
		got, err := s.call(context.Background(), "secret-"+c.Path, "editor.read")
		early <- answer{got, err}
		if c.Path == "fails" {
			return nil, errors.New("no such program")
		}
		p := newPlay()
		s.plays <- p
		return p, nil
	}})
	w := s.attach(false, says("one"))
	open := func(path string) error {
		_, err := w.Open(Plan{Label: "scribe", Path: path, Rows: 6, Cols: 30, Editor: "secret-" + path})
		return err
	}
	none := func(path string) {
		t.Helper()
		if _, err := s.call(t.Context(), "secret-"+path, "editor.read"); !refusedAs(err, rpc.CodeAccessDenied, "not the token") {
			t.Errorf("%s, afterwards: %v", path, err)
		}
		s.h.mu.Lock()
		defer s.h.mu.Unlock()
		if len(s.h.starting) != 0 {
			t.Errorf("%s: %d are still being started", path, len(s.h.starting))
		}
	}

	if err, a := open("runs"), <-early; err != nil || a.err != nil || a.got.(map[string]any)["agent"] != "scribe" {
		t.Fatalf("as it starts: %v %v, opened %v", a.got, a.err, err)
	}
	if _, err := s.call(t.Context(), "secret-runs", "editor.read"); err != nil {
		t.Errorf("once it runs: %v", err)
	}
	if err, a := open("fails"), <-early; err == nil || a.err != nil {
		t.Errorf("one that fails: opened %v, its call %v", err, a.err)
	}
	none("fails")
	if err, a := open("taken"), <-early; err == nil || !refusedAs(a.err, rpc.CodeAccessDenied, "not the token") {
		t.Errorf("one whose window lost the session: opened %v, its call %v %v", err, a.got, a.err)
	}
	s.until("the taken start is forgotten", func() bool { s.h.mu.Lock(); defer s.h.mu.Unlock(); return len(s.h.starting) == 0 })
	none("taken")
}

// TestACallThatWaitsEndsWithItsWindow: it is told that the window changed, and from the moment the session
// is another's the window that was asked may do nothing for it. So it is when the agent stops waiting.
func TestACallThatWaitsEndsWithItsWindow(t *testing.T) {
	s := newEditorStage(t)
	begun, over := make(chan struct{}, 1), make(chan struct{}, 1)
	waits := func(ctx context.Context, _, _ string, _ []any) (any, error) {
		begun <- struct{}{}
		<-ctx.Done()
		over <- struct{}{}
		return "too late", nil
	}
	w := s.attach(false, waits)
	s.agent(w, "scribe", "secret-1")
	ask := func(ctx context.Context) chan error {
		answered := make(chan error, 1)
		go func() { _, err := s.call(ctx, "secret-1", "editor.terminal_run", "true"); answered <- err }()
		s.wait("the window is asked", begun)
		return answered
	}

	ctx, cancel := context.WithCancel(t.Context())
	answered := ask(ctx)
	cancel()
	s.wait("the window hears that the agent waits no more", over)
	<-answered

	for _, how := range []string{"taken", "gone"} {
		answered = ask(t.Context())
		if how == "taken" {
			w = s.attach(true, waits)
		} else {
			_ = w.conn.Close()
		}
		s.wait("the window's call is over: "+how, over)
		if err := <-answered; !refusedAs(err, CodeNoWindow, "the window changed") {
			t.Errorf("%s: %v", how, err)
		}
	}
}

// TestACallThatWaitsEndsWithItsAgent: a call can outlive the agent that made it. Once the agent's program
// is over its caller hears why, and the window is told to do nothing more for it; another agent's call waits
// on, one of the same name started since among them.
func TestACallThatWaitsEndsWithItsAgent(t *testing.T) {
	s := newEditorStage(t)
	begun, over := make(chan string, 3), make(chan string, 3)
	w := s.attach(false, func(ctx context.Context, _, _ string, params []any) (any, error) {
		begun <- params[0].(string)
		<-ctx.Done()
		over <- params[0].(string)
		return "too late", nil
	})
	_, first := s.agent(w, "scribe", "secret-1")
	s.agent(w, "critic", "secret-2")
	s.agent(w, "scribe", "secret-3")
	answers := map[string]chan error{}
	for token, line := range map[string]string{"secret-1": "first", "secret-2": "critic's", "secret-3": "second"} {
		ch := make(chan error, 1)
		answers[line] = ch
		go func() { _, err := s.call(t.Context(), token, "editor.terminal_run", line); ch <- err }()
		if got := <-begun; got != line {
			t.Fatalf("the window was asked %q, want %q", got, line)
		}
	}
	first.exit(0)
	if got := <-over; got != "first" {
		t.Fatalf("the call that ended is %q, want the first agent's", got)
	}
	if err := <-answers["first"]; !refusedAs(err, rpc.CodeAccessDenied, "has ended") {
		t.Fatalf("the caller heard %v", err)
	}
	select {
	case got := <-over:
		t.Fatalf("%q ended with another agent", got)
	case err := <-answers["second"]:
		t.Fatalf("the second agent's call was answered: %v", err)
	case err := <-answers["critic's"]:
		t.Fatalf("the critic's call was answered: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	w.Leave()
	<-answers["second"]
	<-answers["critic's"]
}

// TestACallThatWaitsEndsWithAFailedStart: a server that a start runs first may ask before the agent's
// program is there. When that never comes, the call is over, at the window and for its caller.
func TestACallThatWaitsEndsWithAFailedStart(t *testing.T) {
	begun, over, answered := make(chan struct{}, 1), make(chan struct{}, 1), make(chan error, 1)
	var s editorStage
	s = newEditorStageOf(t, Options{start: func(pty.Cmd) (program, error) {
		go func() {
			_, err := s.call(context.Background(), "secret-1", "editor.terminal_run", "true")
			answered <- err
		}()
		s.wait("the window is asked", begun)
		return nil, errors.New("no such program")
	}})
	w := s.attach(false, func(ctx context.Context, _, _ string, _ []any) (any, error) {
		begun <- struct{}{}
		<-ctx.Done()
		over <- struct{}{}
		return "too late", nil
	})
	if _, err := w.Open(Plan{Label: "scribe", Path: "fails", Rows: 6, Cols: 30, Editor: "secret-1"}); err == nil {
		t.Fatal("a start that failed opened")
	}
	s.wait("the window's call is over", over)
	if err := <-answered; !refusedAs(err, rpc.CodeAccessDenied, "has ended") {
		t.Errorf("the caller heard %v", err)
	}
}

// TestOneAgentsCallsAreBounded: those that wait, and another agent's go through all the same.
func TestOneAgentsCallsAreBounded(t *testing.T) {
	s := newEditorStage(t)
	begun := make(chan struct{}, maxEdits)
	w := s.attach(false, func(ctx context.Context, agent, _ string, _ []any) (any, error) {
		if agent == "scribe" {
			begun <- struct{}{}
			<-ctx.Done()
		}
		return "done", nil
	})
	s.agent(w, "scribe", "secret-1")
	s.agent(w, "critic", "secret-2")
	over := make(chan struct{}, maxEdits)
	for range maxEdits {
		go func() { _, _ = s.call(t.Context(), "secret-1", "editor.read"); over <- struct{}{} }()
	}
	for range maxEdits {
		s.wait("a call reaches the window", begun)
	}
	if _, err := s.call(t.Context(), "secret-1", "editor.read"); !refusedAs(err, rpc.CodeInvalidParams, "wait for the window already") {
		t.Errorf("one more: %v", err)
	}
	if got, err := s.call(t.Context(), "secret-2", "editor.read"); err != nil || got != "done" {
		t.Errorf("another agent's: %v %v", got, err)
	}
	w.Leave()
	for range maxEdits {
		s.wait("the calls end with the window", over)
	}
}

// TestInEditor: the page is at the session's address, once, and the token is the last one named.
func TestInEditor(t *testing.T) {
	environ := []string{"AUTODOC_EDITOR=/old", "A=1", "AUTODOC_EDITOR_TOKEN=old", "AUTODOC_EDITOR_TOKEN=new"}
	got, token := InEditor(environ, "/s")
	if want := []string{"A=1", "AUTODOC_EDITOR_TOKEN=old", "AUTODOC_EDITOR_TOKEN=new", "AUTODOC_EDITOR=/s"}; token != "new" || !reflect.DeepEqual(got, want) {
		t.Errorf("%v with %q", got, token)
	}
	if got, token := InEditor([]string{"A=1"}, "/s"); token != "" || len(got) != 1 {
		t.Errorf("an agent with no token: %v %q", got, token)
	}
}
