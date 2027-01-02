package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/server/rpc/msgpackrpc"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
	lua "github.com/yuin/gopher-lua"

	"github.com/yongjohnlee80/autodoc/core/kind"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// EnvEditorCredentialFile names the file holding an agent's editor token, which `autodoc --editor`
// reads (the agents' own, agents.EnvEditorCredentialFile).
const EnvEditorCredentialFile = agents.EnvEditorCredentialFile

// THE EDITOR SOCKET (docs/decisions/crew.md#the-editor-socket): the page's functions as tools for
// the agents this TUI starts. The TUI serves editor.* on a unix socket of its own,
// <state>/editor/<pid>.sock, mode 0600, and tells its agents where (AUTODOC_EDITOR) and who they
// are (AUTODOC_AGENT); `autodoc --editor <verb> [params]` calls it. Every verb's first param is the
// agent's codename; positions are 1-based, as Lua's. A verb needs a capability of the agent,
// agent:<codename> in the Lua grants (luagate.go), editor.workspace none: without it the call is
// refused at once and the user asked, and an Allow works for the next call. Every edit is one undo
// step; an edit given the revision it read is refused when the text has moved on, and, when it names no
// buffer, when the page is another one than that revision's.
// editor.add_command writes a Lua command into lua/ only after the user's yes.
//
//	editor.document                         {path, workspace, kind, modified, revision, cursor, selection?,
//	                                         disk?, spawn_workspace, foreign_workspace?}                     editor.read
//	editor.workspace                        {spawn_workspace, workspace_in_use, switch?}                     none
//	editor.read [from_line, to_line]        {text, revision}                                                 editor.read
//	editor.find term [opts]                 [[l1, c1, l2, c2], …]                                            editor.read
//	editor.insert line col text [rev]       {line, col, revision}                                            editor.write
//	editor.replace l1 c1 l2 c2 text [rev]   {line, col, revision}                                            editor.write
//	editor.delete l1 c1 l2 c2 [rev]         {revision}                                                       editor.write
//	editor.run line                         {ok}                                                             commands
//	editor.open path                        {opening}: absolute, or relative to the workspace in use        commands
//	editor.commands                         [{id, title, source, name?, aliases?, args?, help?}, …]          none
//	editor.add_command name source          {installed}, once the user answered                              asked each time
//	editor.terminal_run line                {started, tab, exit_by_mail}, once the user answered Run         terminal, and asked each time
//
// The editor.workspace row: docs/decisions/crew.md#workspace-switches-are-told-not-imposed.
//
// Param 1 of every verb is the agent's token, $AUTODOC_EDITOR_TOKEN: a secret made when AutoDoc
// started the agent, which the socket knows it by. A process of the same user can read another's
// environment, so the grants keep the user's agents to what each was allowed; they are no defense
// against the user's own hostile programs (docs/decisions/crew.md#editor-tokens-and-their-limit).

// The codes an editor verb refuses with, beside golib's invalid params.
const (
	codeEditorNotAgent         = golibrpc.CodeAccessDenied // param 1 is not the token of an agent AutoDoc started
	codeEditorNotGranted int64 = -32098                    // the capability is not granted: the user is asked by a card; wait for their answer by mail, then call again
	codeEditorStale      int64 = -32095                    // the text is not the revision the agent read
	codeEditorReadOnly   int64 = -32096                    // the page is read-only
	codeEditorRefused    int64 = -32097                    // the user said no, or the command line failed
)

// editorSocket is the socket being served: its path, and how to stop it.
type editorSocket struct {
	path string
	stop context.CancelFunc
}

// editorRequestWait is how long a request waits for the UI loop to reach it.
// NOTE: deadline: msgpack-rpc carries no cancellation, so an agent's own timeout never reaches the
// TUI; past this, a request the loop has not reached is refused and, when the loop gets to it, does
// nothing.
const editorRequestWait = 10 * time.Second

// startEditorSocket listens at <dir>/<pid>.sock (on Windows, a pipe named for it) and serves
// editor.* until the host stops. A failure is said and the TUI runs on without it.
func (h *Host) startEditorSocket(dir string) {
	if dir == "" {
		return
	}
	// the socket is the user's alone, and another user's process is closed unanswered, as at the
	// daemon's: per OS, in listenEditor (editorsocket_unix.go, editorsocket_other.go)
	ln, path, err := listenEditor(dir, fmt.Sprintf("%d.sock", os.Getpid()))
	if err != nil {
		h.p.Post(func() { h.failed(h.tr("autodoc.notice.editorsocket.the_editor_socket_for_agents"), err) })
		return
	}
	srv := golibrpc.New(msgpackrpc.New(nil), golibrpc.WithListener(ln))
	for verb, call := range h.editorVerbs() {
		srv.Handle(verb, h.bySocket(call))
	}
	ctx, cancel := context.WithCancel(h.ctx)
	go func() { _ = srv.Run(ctx) }()
	h.editorSock = &editorSocket{path: path, stop: func() { cancel(); unlistenEditor(path) }}
}

// editorSocketPath is where the agents reach the page; "" without the socket.
func (h *Host) editorSocketPath() string {
	if h.editorSock == nil {
		return ""
	}
	return h.editorSock.path
}

// onLoopFor runs fn on the UI loop and waits for its answer, or for ctx (the connection's, which
// ends when the agent hangs up) or the request's deadline, whichever ends first.
func onLoopFor[T any](ctx context.Context, h *Host, fn func() (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(time.Duration(h.editorWait.Load()), editorRequestWait))
	defer cancel()
	type answer struct {
		v   T
		err error
	}
	ch := make(chan answer, 1)
	h.p.Post(func() {
		// a request that stopped waiting (its agent hung up, its deadline passed) does nothing: no
		// edit, no card, after the agent was told it failed
		if err := ctx.Err(); err != nil {
			ch <- answer{err: err}
			return
		}
		v, err := fn()
		ch <- answer{v, err}
	})
	select {
	case a := <-ch:
		return a.v, a.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// editorCall answers one verb for the agent that caller says, which is asked on the loop.
type editorCall func(ctx context.Context, caller editorCaller, a editorArgs) (any, error)

type editorCaller func() (agent string, err error)

// stillThere is why the call that a card was opened for is over by the user's yes: its agent stopped
// waiting, or has ended, as a card can stay open longer than the agent runs; nil when it goes on. An
// agent of a session is known by the session's process, which ends ctx once its word has come here
// (sessionhost.EditFunc): a yes that crosses it still goes on. On the loop only.
func stillThere(ctx context.Context, caller editorCaller) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := caller()
	return err
}

// editorArgs are a request's params after the agent's token.
type editorArgs []any

func invalid(format string, args ...any) error {
	return &golibrpc.Error{Code: golibrpc.CodeInvalidParams, Message: fmt.Sprintf(format, args...)}
}

func (a editorArgs) str(i int, what string) (string, error) {
	if i < len(a) {
		if s, ok := a[i].(string); ok {
			return s, nil
		}
	}
	return "", invalid("param %d, %s, is a string", i+2, what)
}

// num is param i as a whole number; given false when it is absent (or nil) and optional.
func (a editorArgs) num(i int, what string, optional bool) (n int, given bool, err error) {
	if i >= len(a) || a[i] == nil {
		if optional {
			return 0, false, nil
		}
		return 0, false, invalid("param %d, %s, is a number", i+2, what)
	}
	switch v := a[i].(type) {
	case int64:
		return int(v), true, nil
	case uint64:
		return int(v), true, nil
	case int:
		return v, true, nil
	case float64:
		if v == float64(int(v)) {
			return int(v), true, nil
		}
	}
	return 0, false, invalid("param %d, %s, is a whole number", i+2, what)
}

// pos is params i and i+1 as a 1-based (line, col).
func (a editorArgs) pos(i int) (editor.TextPos, error) {
	l, _, err := a.num(i, "a line", false)
	if err != nil {
		return editor.TextPos{}, err
	}
	c, _, err := a.num(i+1, "a column", false)
	return editor.TextPos{Line: l - 1, Col: c - 1}, err
}

// editorVerbs are the page's verbs, as the window's own socket and its session both answer them.
func (h *Host) editorVerbs() map[string]editorCall {
	return map[string]editorCall{
		"editor.buffers":  h.editorVerb("editor.read", h.editorBuffers),
		"editor.document": h.editorVerb("editor.read", h.editorDocument),
		// no grant: names, roots and a path
		// (docs/decisions/crew.md#workspace-switches-are-told-not-imposed)
		"editor.workspace":    h.editorVerb("", h.editorWorkspace),
		"editor.read":         h.editorVerb("editor.read", h.editorRead),
		"editor.find":         h.editorVerb("editor.read", h.editorFind),
		"editor.insert":       h.editorVerb("editor.write", h.editorInsert),
		"editor.replace":      h.editorVerb("editor.write", h.editorReplace),
		"editor.delete":       h.editorVerb("editor.write", h.editorDelete),
		"editor.run":          h.editorVerb("commands", h.editorRun),
		"editor.open":         h.editorVerb("commands", h.editorOpen), // what editor.run ":open" does, no more
		"editor.commands":     h.editorVerb("", h.editorCommands),     // no grant: names and help, as F1 shows them
		"editor.add_command":  h.editorAddCommand,
		"editor.terminal_run": h.editorTerminalRun, // the grant, then a card for each line (editorterminal.go)
	}
}

// bySocket is call at the window's own socket.
func (h *Host) bySocket(call editorCall) golibrpc.Handler {
	return func(ctx context.Context, req *golibrpc.Request) (any, error) {
		token, a := "", editorArgs(nil)
		if len(req.Params) > 0 {
			token, _ = req.Params[0].(string)
			a = req.Params[1:]
		}
		return call(ctx, func() (string, error) { return h.agentOf(token) }, a)
	}
}

// sessionEdit answers a call that reached the session's own process (sessionhost.EditFunc), which knows
// the agent by its token and says who it is.
func (h *Host) sessionEdit(ctx context.Context, agent, verb string, params []any) (any, error) {
	call := h.editorVerbs()[verb]
	if call == nil {
		return nil, &golibrpc.Error{Code: golibrpc.CodeMethodNotFound, Message: "this window has no " + verb}
	}
	return call(ctx, func() (string, error) { return agent, nil }, params)
}

// agentOf is the agent a request at the window's own socket comes from: its first param is the secret
// the agent was started with ($AUTODOC_EDITOR_TOKEN), never a name it chooses, so one agent cannot use
// another's grants. Agents whose session this window has no more are another window's.
// Those of a session whose process serves the page are known there alone.
// It reads the token registry, which agent launches write on the UI loop: call it on the loop only.
func (h *Host) agentOf(token string) (string, error) {
	if agent := h.agents.AgentOfToken(token); agent != "" && (h.work == nil || !h.work.goesOn() && !h.work.handedOver(token)) {
		return agent, nil
	}
	return "", &golibrpc.Error{Code: codeEditorNotAgent,
		Message: "param 1 is not an agent's token: only the agents this AutoDoc window started reach the page here ($AUTODOC_EDITOR_TOKEN). " +
			"An agent that was started before the window was must be started again: ask the user"}
}

// editorVerb is fn as a verb's answer: run on the loop, for an agent granted capability; "" needs none.
func (h *Host) editorVerb(capability string, fn func(agent string, a editorArgs) (any, error)) editorCall {
	return func(ctx context.Context, caller editorCaller, a editorArgs) (any, error) {
		return onLoopFor(ctx, h, func() (any, error) {
			agent, err := caller() // on the loop, where agent launches write the tokens
			if err != nil {
				return nil, err
			}
			if err := h.ungranted(agent, capability); err != nil {
				return nil, err
			}
			return fn(agent, a)
		})
	}
}

// ungranted is the refusal of an agent's call that needs capability ("" for none) it has no grant
// for, the user asked as the refusal says (luaGrants.Request); nil when granted. On the loop only.
func (h *Host) ungranted(agent, capability string) error {
	who := "agent:" + agent
	g := luaGrants{h}
	if capability == "" || g.Granted(who, capability) {
		return nil
	}
	g.Request(who, []string{capability})
	told := ""
	if _, _, held := h.crewHeld(); held {
		told = "; their answer comes to you as mail" // grantAnswered
	}
	return &golibrpc.Error{Code: codeEditorNotGranted,
		Message: fmt.Sprintf("needs %s: not granted (the user is asked%s)", capability, told)}
}

// socketBuffer is the buffer a verb acts on: its optional trailing param i (a buffer number), or
// the active buffer without it; and that buffer's editor (editorFor). An unknown number is refused.
func (h *Host) socketBuffer(a editorArgs, i int) (*openBuffer, *editor.EditorCore, error) {
	n, given, err := a.num(i, "the buffer", true)
	if err != nil {
		return nil, nil, err
	}
	b := h.active
	if given {
		if b = h.bufferNumbered(n); b == nil || b.buf == nil {
			return nil, nil, &golibrpc.Error{Code: codeEditorRefused, Message: fmt.Sprintf("no buffer %d", n)}
		}
	}
	return b, h.editorFor(b), nil
}

// editorBuffers is editor.buffers: every open buffer, in opening order.
func (h *Host) editorBuffers(agent string, _ editorArgs) (any, error) {
	out := []any{}
	for _, b := range h.buffers {
		row := map[string]any{"n": b.n, "modified": b.file.dirty, "active": b == h.active}
		if b.buf != nil {
			row["revision"] = b.buf.Revision()
		}
		if b.file.open {
			row["path"] = b.file.path
			if b.file.ws != "" {
				row["workspace"] = b.file.ws
			}
			h.agents.MarkForeign(agent, b.file.ws, row)
		}
		out = append(out, row)
	}
	if _, read := h.revisionOf[agent]; !read { // the page's is in the list; one that was read stays what it was
		h.revisionOf[agent] = h.active.n
	}
	return out, nil
}

func (h *Host) editorDocument(agent string, a editorArgs) (any, error) {
	b, c, err := h.socketBuffer(a, 0)
	if err != nil {
		return nil, err
	}
	cur := c.Cursor()
	doc := map[string]any{
		"buffer": b.n, "kind": kind.Markdown.String(), "modified": c.Modified(), "revision": c.Revision(),
		"cursor": []any{cur.Line + 1, cur.Col + 1}, "read_only": c.ReadOnly(),
	}
	h.revisionOf[agent] = b.n
	if b.file.open {
		doc["path"], doc["kind"] = b.file.path, h.resolver().Of(b.file.path).String()
		if b.file.ws != "" {
			doc["workspace"] = b.file.ws
		}
		switch b.file.disk { // how the file stands on disk, when not as the buffer read it
		case diskChanged:
			doc["disk"] = "changed"
		case diskDeleted:
			doc["disk"] = "deleted"
		}
		h.agents.MarkForeign(agent, b.file.ws, doc)
	}
	if r, ok := c.Selection(); ok {
		doc["selection"] = []any{r.From.Line + 1, r.From.Col + 1, r.To.Line + 1, r.To.Col + 1}
	}
	return doc, nil
}

func (h *Host) editorRead(agent string, a editorArgs) (any, error) {
	b, ed, err := h.socketBuffer(a, 2)
	if err != nil {
		return nil, err
	}
	lines := ed.Lines()
	from, given, err := a.num(0, "the first line", true)
	if err != nil {
		return nil, err
	}
	if !given {
		from = 1
	}
	to, given, err := a.num(1, "the last line", true)
	if err != nil {
		return nil, err
	}
	if !given {
		to = len(lines)
	}
	from, to = max(from, 1), min(to, len(lines))
	text := ""
	if from <= to {
		text = strings.Join(lines[from-1:to], "\n")
	}
	h.revisionOf[agent] = b.n
	return map[string]any{"text": text, "revision": ed.Revision()}, nil
}

func (h *Host) editorFind(_ string, a editorArgs) (any, error) {
	term, err := a.str(0, "the term")
	if err != nil {
		return nil, err
	}
	_, ed, err := h.socketBuffer(a, 2)
	if err != nil {
		return nil, err
	}
	var o editor.FindOptions
	if len(a) > 1 {
		if m, ok := a[1].(map[string]any); ok {
			o.IgnoreCase, _ = m["ignore_case"].(bool)
			o.WholeWord, _ = m["whole_word"].(bool)
		}
	}
	out := []any{}
	for _, r := range ed.FindAll(term, o) {
		out = append(out, []any{r.From.Line + 1, r.From.Col + 1, r.To.Line + 1, r.To.Col + 1})
	}
	return out, nil
}

// edit runs fn on buffer b's editor ed as one undo step, refused on a read-only buffer or one whose
// text is not at the revision param rev gives (absent: whatever it is). Revisions are a buffer's own, so two
// may be at one: without a buffer's number, the param after rev, the page must be the buffer that agent was
// last given a revision of. A buffer not shown is told of the edit as the shown one is by its textChanged
// (bufferEdited).
func (h *Host) edit(agent string, a editorArgs, rev int, b *openBuffer, ed *editor.EditorCore, fn func(ed *editor.EditorCore) (editor.TextPos, error)) (any, error) {
	if want, given, err := a.num(rev, "the revision read", true); err != nil {
		return nil, err
	} else if given && uint64(want) != ed.Revision() {
		return nil, &golibrpc.Error{Code: codeEditorStale,
			Message: fmt.Sprintf("the text is at revision %d, not %d: read it again", ed.Revision(), want)}
	} else if read, ok := h.revisionOf[agent]; given && ok && read != b.n && (len(a) <= rev+1 || a[rev+1] == nil) {
		return nil, &golibrpc.Error{Code: codeEditorStale,
			Message: fmt.Sprintf("the page is buffer %d now, and the revision was read of buffer %d: read it again, or give the buffer's number after the revision", b.n, read)}
	}
	if ed.ReadOnly() {
		return nil, &golibrpc.Error{Code: codeEditorReadOnly, Message: "the page is read-only"}
	}
	if h.splitOf(b) == nil { // asked before the edit: a watcher of it may change what is shown
		defer h.heardEdit(b)
	}
	var end editor.TextPos
	err := ed.Batch(func() error {
		var err error
		end, err = fn(ed)
		return err
	})
	if errors.Is(err, editor.ErrReadOnly) {
		return nil, &golibrpc.Error{Code: codeEditorReadOnly, Message: "the page is read-only"}
	}
	if err != nil {
		return nil, err
	}
	h.revisionOf[agent] = b.n
	return map[string]any{"line": end.Line + 1, "col": end.Col + 1, "revision": ed.Revision()}, nil
}

func (h *Host) editorInsert(agent string, a editorArgs) (any, error) {
	p, err := a.pos(0)
	if err != nil {
		return nil, err
	}
	text, err := a.str(2, "the text")
	if err != nil {
		return nil, err
	}
	b, ed, err := h.socketBuffer(a, 4)
	if err != nil {
		return nil, err
	}
	return h.edit(agent, a, 3, b, ed, func(ed *editor.EditorCore) (editor.TextPos, error) { return ed.Insert(p, text) })
}

func (h *Host) editorReplace(agent string, a editorArgs) (any, error) {
	from, err := a.pos(0)
	if err != nil {
		return nil, err
	}
	to, err := a.pos(2)
	if err != nil {
		return nil, err
	}
	text, err := a.str(4, "the text")
	if err != nil {
		return nil, err
	}
	b, ed, err := h.socketBuffer(a, 6)
	if err != nil {
		return nil, err
	}
	return h.edit(agent, a, 5, b, ed, func(ed *editor.EditorCore) (editor.TextPos, error) {
		return ed.Replace(editor.TextRange{From: from, To: to}, text)
	})
}

func (h *Host) editorDelete(agent string, a editorArgs) (any, error) {
	from, err := a.pos(0)
	if err != nil {
		return nil, err
	}
	to, err := a.pos(2)
	if err != nil {
		return nil, err
	}
	b, ed, err := h.socketBuffer(a, 5)
	if err != nil {
		return nil, err
	}
	res, err := h.edit(agent, a, 4, b, ed, func(ed *editor.EditorCore) (editor.TextPos, error) {
		return from, ed.Delete(editor.TextRange{From: from, To: to})
	})
	if m, ok := res.(map[string]any); ok {
		res = map[string]any{"revision": m["revision"]}
	}
	return res, err
}

func (h *Host) editorRun(_ string, a editorArgs) (any, error) {
	line, err := a.str(0, "the command line")
	if err != nil {
		return nil, err
	}
	b, ed, err := h.socketBuffer(a, 1)
	if err != nil {
		return nil, err
	}
	// a command run on a buffer not shown runs on its headless editor, by the user's code: the
	// catalog's commands take the core they are run on (CommandContext.Core)
	before := ed.Revision()
	err = ed.RunCommand(line)
	if ed.Revision() != before {
		h.bufferEdited(b)
	}
	if err != nil {
		return nil, commandLineRefusal(line, err)
	}
	return map[string]any{"ok": true}, nil
}

// editorAddCommand is editor.add_command name source: the source must compile; the user is asked,
// showing it; Yes writes lua/<name>.lua (never over a file there) and reloads the scripts. The call
// waits for the answer, never the loop.
func (h *Host) editorAddCommand(ctx context.Context, caller editorCaller, a editorArgs) (any, error) {
	name, err := a.str(0, "the command file's name")
	if err != nil {
		return nil, err
	}
	src, err := a.str(1, "the Lua source")
	if err != nil {
		return nil, err
	}
	if !validPackageName(name) {
		return nil, invalid("the name is letters, digits, - and _, not %q", name)
	}
	// the card shows the whole source, and what is written is exactly what it showed
	if lines := strings.Count(src, "\n") + 1; lines > maxAgentScriptLines || len(src) > maxAgentScriptBytes {
		return nil, invalid("the source is %d lines, %d bytes: a command the user is asked about is at most %d lines and %d bytes, shown whole",
			lines, len(src), maxAgentScriptLines, maxAgentScriptBytes)
	}
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	_, cerr := L.Load(strings.NewReader(src), name+".lua")
	L.Close()
	if cerr != nil {
		return nil, invalid("the source does not compile: %s", firstLine(cerr.Error()))
	}
	answered := make(chan error, 1)
	if _, err := onLoopFor(ctx, h, func() (bool, error) {
		agent, err := caller()
		if err != nil {
			return false, err
		}
		if h.luaDir == "" {
			return false, &golibrpc.Error{Code: codeEditorRefused, Message: "no Lua folder"}
		}
		path := filepath.Join(h.luaDir, name+".lua")
		if _, err := os.Stat(path); err == nil {
			return false, &golibrpc.Error{Code: codeEditorRefused, Message: "lua/" + name + ".lua exists: it is the user's"}
		}
		h.ask(feature.Question{
			Title: h.trf("autodoc.question.editorsocket.let_the_agent_add_the_lua_command_file_lua", agent, name),
			Text:  src,
			Yes:   h.tr("autodoc.question.editorsocket.add_it"), No: h.tr("autodoc.question.editorsocket.no"),
			OnYes: func() {
				if err := stillThere(ctx, caller); err != nil { // nothing is written for no one
					h.notify(h.trf("autodoc.notice.editorsocket.not_added_the_agent_stopped_waiting", agent))
					answered <- err
					return
				}
				answered <- h.writeAgentScript(path, src)
			},
			OnCancel: func() {
				answered <- &golibrpc.Error{Code: codeEditorRefused, Message: "the user did not add it"}
			},
		})
		return true, nil
	}); err != nil {
		return nil, err
	}
	select {
	case err := <-answered:
		if err != nil {
			return nil, err
		}
		return map[string]any{"installed": true}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// writeAgentScript writes an agent's command file, new, then reloads the scripts. It is created at
// the Yes, exclusively: a file there by then (the user's, another card's, a link) is never
// replaced, and the agent is told so.
func (h *Host) writeAgentScript(path, src string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := agents.NewAgentFile(path)
	if err != nil {
		return &golibrpc.Error{Code: codeEditorRefused, Message: "not written: " + err.Error()}
	}
	_, err = f.WriteString(src)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := h.reloadScripts(); err != nil {
		h.notify(err.Error())
	}
	return nil
}

// The largest command an agent may offer: the card shows it whole.
const (
	maxAgentScriptLines = 60
	maxAgentScriptBytes = 4096
)
