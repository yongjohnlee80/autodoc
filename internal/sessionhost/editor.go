package sessionhost

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"unicode/utf8"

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
	errTooMany = &rpc.Error{Code: rpc.CodeInvalidParams,
		Message: fmt.Sprintf("%d of your calls wait for the window already: wait for their answers first", maxEdits)}
	errAgentEnded = &rpc.Error{Code: rpc.CodeAccessDenied,
		Message: "the agent that asked has ended, so its call is over: what the window had begun may have been done"}
	errWindowWent = &rpc.Error{Code: CodeNoWindow,
		Message: "the window changed before it answered: what it had begun may have been done, so look first, then ask again"}
)

// EditFunc is a window's answer to an agent's call of one of EditorVerbs. ctx ends when the agent stops
// waiting, and when the session is this window's no more: nothing may be done for the call from then on.
type EditFunc func(ctx context.Context, agent, verb string, params []any) (any, error)

// editAsk is a call that the window is asked to answer.
type editAsk struct {
	No     uint32          `json:"no"`
	Agent  string          `json:"agent"`
	Verb   string          `json:"verb"`
	Params json.RawMessage `json:"params"` // a list
}

// What may wait in this process, which holds all of the session's agents: calls of one agent, and a
// call's params in bytes.
const (
	maxEdits      = 32
	maxEditParams = 4 << 20
)

// waitingEdit is a call that the window has not answered.
type waitingEdit struct {
	agent, token string
	answer       chan editAnswer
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

// startingAgent is an agent whose program is being started for by's window: it, a hook of its or its
// server may call before the start is over.
type startingAgent struct {
	by           *attachment
	label, token string
}

// notStarted forgets a start that came to nothing.
func (h *Host) notStarted(id uint32) {
	h.mu.Lock()
	token := h.starting[id].token
	delete(h.starting, id)
	h.mu.Unlock()
	h.agentEnded(token)
}

// agentEnded ends the calls that wait at the window for the agent known by token, whose program is over:
// once the window has heard it, a card that asks the user for it can't say yes any more; a yes that is on
// its way then still acts. A call may outlive its agent, as the process that made it needn't end with the
// agent.
func (h *Host) agentEnded(token string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if token == "" || h.at == nil {
		return
	}
	for no, e := range h.at.edits {
		if e.token == token {
			h.at.out.send(told(kindEditOver, 0, editAnswer{No: no}))
			h.at.edited(editAnswer{No: no, Code: errAgentEnded.Code, Err: errAgentEnded.Message})
		}
	}
}

// agentOf is the agent that runs with token, or is being started with it for the window that has the
// session, "" for none. One whose window lost the session meanwhile is hung up, and reaches no other.
// With the lock held.
func (h *Host) agentOf(token string) string {
	is := func(its string) bool {
		return token != "" && its != "" && subtle.ConstantTimeCompare([]byte(token), []byte(its)) == 1
	}
	for _, t := range h.terminals {
		if is(t.editor) && t.over.Load() == nil {
			return t.label
		}
	}
	for _, s := range h.starting {
		if is(s.token) && s.by == h.at {
			return s.label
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
	params, err := editParams(req.Params)
	if err != nil {
		return nil, err
	}
	a, no, answer, err := h.askWindow(token, req.Method, params)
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

// editParams are the params after the token, as they go to the window: JSON, so what it would change on
// the way, and with it the page, is refused.
func editParams(params []any) (json.RawMessage, error) {
	refused := func(why string) error { return &rpc.Error{Code: rpc.CodeInvalidParams, Message: why} }
	if len(params) == 0 {
		return json.RawMessage("[]"), nil
	}
	if !isText(params[1:]) {
		return nil, refused("the params hold bytes, or text that is no UTF-8")
	}
	b, err := json.Marshal(params[1:])
	switch {
	case err != nil:
		return nil, refused("the params can't be passed on to the window")
	case len(b) > maxEditParams:
		return nil, refused(fmt.Sprintf("the params are %d bytes: at most %d are passed on to the window", len(b), maxEditParams))
	}
	return b, nil
}

// isText is whether every string in v is UTF-8, and nothing in it is bytes.
func isText(v any) bool {
	switch v := v.(type) {
	case []byte:
		return false
	case string:
		return utf8.ValidString(v)
	case []any:
		for _, e := range v {
			if !isText(e) {
				return false
			}
		}
	case map[string]any:
		for k, e := range v {
			if !utf8.ValidString(k) || !isText(e) {
				return false
			}
		}
	}
	return true
}

// askWindow sends the call to the window there is, under one lock with the look at who that is.
func (h *Host) askWindow(token, verb string, params json.RawMessage) (a *attachment, no uint32, answer chan editAnswer, err error) {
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
	waiting := 0
	for _, e := range a.edits {
		if e.agent == agent {
			waiting++
		}
	}
	if waiting >= maxEdits {
		return nil, 0, nil, errTooMany
	}
	a.lastEdit++
	answer = make(chan editAnswer, 1)
	a.edits[a.lastEdit] = waitingEdit{agent, token, answer}
	a.out.send(told(kindEdit, 0, editAsk{No: a.lastEdit, Agent: agent, Verb: verb, Params: params}))
	return a, a.lastEdit, answer, nil
}

// edited is a's answer to a call. With the lock held.
func (a *attachment) edited(got editAnswer) {
	if e, ok := a.edits[got.No]; ok {
		delete(a.edits, got.No)
		e.answer <- got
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
		params := ask.params()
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

// params are the call's, with whole numbers as the window's own socket has them.
func (e editAsk) params() []any {
	var v []any
	d := json.NewDecoder(bytes.NewReader(e.Params))
	d.UseNumber()
	_ = d.Decode(&v) // the host wrote it
	whole(v)
	return v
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
