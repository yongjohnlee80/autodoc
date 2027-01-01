package sessionhost

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/server/rpc/msgpackrpc"

	"github.com/yongjohnlee80/autodoc/internal/ipc"
)

// THE SESSION'S EDITOR ADDRESS (docs/decisions/sessions.md#an-agents-way-to-the-page). An agent is told
// once, as it starts, where the page is and by which token it is known there. So the host serves that
// address for as long as the session lives, and knows its agents by their tokens; the page is the
// window's that is attached, which is asked with the agent's name and never sees the token.

// EditorVerbs are the page's verbs that the host passes on: all of a window's (tui's test compares them).
var EditorVerbs = []string{"editor.buffers", "editor.document", "editor.workspace", "editor.read", "editor.find", "editor.insert",
	"editor.replace", "editor.delete", "editor.run", "editor.open", "editor.commands", "editor.add_command", "editor.terminal_run"}

// CodeNoWindow refuses an editor verb that no window is there for, or whose window went before it answered.
const CodeNoWindow int64 = -32099

var (
	errNotAgent = &rpc.Error{Code: rpc.CodeAccessDenied,
		Message: "param 1 is not the token of an agent that runs in this session ($AUTODOC_EDITOR_TOKEN)"}
	errNoWindow = &rpc.Error{Code: CodeNoWindow,
		Message: "no AutoDoc window has this session open, so there is no page and no terminal: ask again once the user has opened it"}
	errOldWindow = &rpc.Error{Code: CodeNoWindow,
		Message: "the AutoDoc window that has this session is an older version, which agents reach only from the window they were started in: ask the user to update it"}
	errWindowWent = &rpc.Error{Code: CodeNoWindow,
		Message: "the window changed before it answered: what it had begun may have been done, so look first, then ask again"}
)

// EditFunc is a window's answer to an agent's call of one of EditorVerbs. ctx ends when the agent stops
// waiting, and when the session is this window's no more: nothing may be done for the call from then on.
type EditFunc func(ctx context.Context, agent, verb string, params []any) (any, error)

// editAsk is a call that the window is asked to answer.
type editAsk struct {
	No     uint32 `json:"no"`
	Agent  string `json:"agent"`
	Verb   string `json:"verb"`
	Params []any  `json:"params,omitempty"`
}

// editAnswer is its answer, and with No alone the host's word that nobody waits for one any more.
type editAnswer struct {
	No     uint32 `json:"no"`
	Result any    `json:"result,omitempty"`
	Code   int64  `json:"code,omitempty"`
	Err    string `json:"err,omitempty"`
}

func editorAddress(stateDir, id string) string { return ipc.AddrIn(Folder(stateDir), id+".ed") }

// openEditor serves the session's editor address in stateDir until the function it answers is called. A
// session that can't have one is as good otherwise, and its windows give their agents their own.
func (h *Host) openEditor(stateDir string) (remove func()) {
	refused := func(err error) { fmt.Fprintln(os.Stderr, "session host: the editor's address:", err) }
	addr := editorAddress(stateDir, h.opts.Session)
	ln, err := ipc.Listen(addr, refused)
	if err != nil {
		refused(err)
		return func() {}
	}
	h.ServeEditor(ln, addr)
	return ln.Remove
}

// ServeEditor answers the agents' calls at ln, which lets in this user's processes alone, until the
// session ends; addr is what the windows tell the agents. It is called before Serve, and returns at once.
func (h *Host) ServeEditor(ln net.Listener, addr string) {
	h.editorAt = addr
	srv := rpc.New(msgpackrpc.New(nil), rpc.WithListener(ln))
	for _, verb := range EditorVerbs {
		srv.Handle(verb, h.edit)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = srv.Run(ctx) }()
	go func() { <-h.done; cancel() }()
}

// agentOf is the agent that runs with token, "" for none. With the lock held.
func (h *Host) agentOf(token string) string {
	for _, t := range h.terminals {
		if token != "" && t.editor != "" && t.over.Load() == nil && subtle.ConstantTimeCompare([]byte(token), []byte(t.editor)) == 1 {
			return t.label
		}
	}
	return ""
}

// edit passes an agent's call to the window that has the session, and its answer back.
func (h *Host) edit(ctx context.Context, req *rpc.Request) (any, error) {
	token := ""
	if len(req.Params) > 0 {
		token, _ = req.Params[0].(string)
	}
	a, no, answer, err := h.askWindow(token, req)
	if err != nil {
		return nil, err
	}
	select {
	case got := <-answer:
		return got.value()
	case <-a.gone:
		select {
		case got := <-answer: // it answered just before
			return got.value()
		default:
			return nil, errWindowWent
		}
	case <-ctx.Done():
		h.holding(a, func() {
			delete(a.edits, no)
			a.out.send(told(kindEditOver, 0, editAnswer{No: no}))
		})
		return nil, ctx.Err()
	}
}

// askWindow sends the call to the window there is, under one lock with the look at who that is.
func (h *Host) askWindow(token string, req *rpc.Request) (a *attachment, no uint32, answer chan editAnswer, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	agent := h.agentOf(token)
	if agent == "" {
		return nil, 0, nil, errNotAgent
	}
	if a = h.at; a == nil || h.ending {
		return nil, 0, nil, errNoWindow
	}
	if !a.answers {
		return nil, 0, nil, errOldWindow
	}
	a.lastEdit++
	f, err := tell(kindEdit, 0, editAsk{No: a.lastEdit, Agent: agent, Verb: req.Method, Params: req.Params[1:]})
	if err != nil {
		return nil, 0, nil, &rpc.Error{Code: rpc.CodeInvalidParams, Message: "the params can't be passed on to the window"}
	}
	answer = make(chan editAnswer, 1)
	a.edits[a.lastEdit] = answer
	a.out.send(f)
	return a, a.lastEdit, answer, nil
}

// edited is a's answer to a call. With the lock held.
func (a *attachment) edited(got editAnswer) {
	if answer := a.edits[got.No]; answer != nil {
		delete(a.edits, got.No)
		answer <- got
	}
}

func (e editAnswer) value() (any, error) {
	if e.Code != 0 {
		return nil, &rpc.Error{Code: e.Code, Message: e.Err}
	}
	return whole(e.Result), nil
}

// WindowOption is something more that a window does.
type WindowOption func(*Window)

// Answers has the window answer the agents' calls of the page, by fn: each is run on a goroutine of its own.
func Answers(fn EditFunc) WindowOption { return func(w *Window) { w.edit = fn } }

// EditorAddr is where the session's agents reach the page of whichever window is attached; "" when the
// host is an older one, which has no such address.
func (w *Window) EditorAddr() string { return w.welcome.Editor }

// answerEdit answers an agent's call, on a goroutine of its own.
func (w *Window) answerEdit(ask editAsk) {
	ctx, cancel := context.WithCancel(w.editing)
	w.mu.Lock()
	w.edits[ask.No] = cancel
	w.mu.Unlock()
	go func() {
		defer w.editOver(ask.No)
		params, _ := whole(ask.Params).([]any)
		out := editAnswer{No: ask.No}
		v, err := w.edit(ctx, ask.Agent, ask.Verb, params)
		var re *rpc.Error
		switch {
		case errors.As(err, &re):
			out.Code, out.Err = re.Code, re.Message
		case err != nil: // its text is no agent's to read, as on a socket
			out.Code, out.Err = rpc.CodeInternal, "internal error"
		default:
			out.Result = v
		}
		f, err := tell(kindEdited, 0, out)
		if err != nil {
			f = told(kindEdited, 0, editAnswer{No: ask.No, Code: rpc.CodeInternal, Err: "the answer can't be passed on"})
		}
		w.out.send(f)
	}()
}

// editOver ends the call of that number, if it still goes on.
func (w *Window) editOver(no uint32) {
	w.mu.Lock()
	cancel := w.edits[no]
	delete(w.edits, no)
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// InEditor is environ, an agent's environment, with the page at addr, and the token that the agent is
// known by there; "" when it has none, and environ is as it was.
func InEditor(environ []string, addr string) (out []string, token string) {
	const at, secret = "AUTODOC_EDITOR=", "AUTODOC_EDITOR_TOKEN="
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, secret); ok {
			token = v // the last one holds
		}
	}
	if token == "" {
		return environ, ""
	}
	for _, kv := range environ {
		if !strings.HasPrefix(kv, at) {
			out = append(out, kv)
		}
	}
	return append(out, at+addr), token
}
