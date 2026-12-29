package crew

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	"github.com/yongjohnlee80/autodoc/core/inbox"
	"github.com/yongjohnlee80/autodoc/core/mail"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE WINDOW'S ASSIGNMENT FEED (docs/decisions/crew.md#an-assignment-reaches-a-window-agent).
//
// A task assigned to one of the window's agents, autodoc:<codename>, from outside the window (a bare
// `autodoc --call todos.add` or `todos.assign`, an agent's, a script's) reaches that agent: the
// window reads the daemon's change log (todos.changes) as its own consumer, autodoc-window:<scope>,
// and mails each such assignment to the agent through the crew. Neovim's notifier skips autodoc:
// assignees, so the window is the one that delivers them.
//
//   - Only its own agents: a crew profile in the window's scope by that codename. Another window's
//     agent is its window's.
//   - Not a panel's own: A in the todos panel assigns with its window's scope and hands the task
//     over itself (todos_assign.go), so an assignment made in a window's scope, this window's or
//     another's, is skipped here. Windows share one list of agent profiles, so two of them may
//     each have a crew profile of one codename: were the other window's feed to mail its agent
//     too, two agents would take the one task, and a start the user declined in the panel would
//     be made up for by another window.
//   - A notice, never a task the user typed: kind message, subject "[todos] task assigned to you:
//     <title>", its body stating the assignment and quoting its reason. From whoever made it, as the
//     daemon recorded it (docs/decisions/todos.md#an-assignment-says-who-made-it): the user's surface's
//     is the user's mail (inbox.send); an agent's is sent by the daemon from that agent
//     (inbox.forward), with the peer marker, so a peer's reason is never read as the user's.
//   - Queued, not fired: the daemon wakes the agent as for any mail, and a stopped agent finds it
//     when it starts. Keyed by the change (todo-<store>-<seq>, as Neovim keys its own), so asking
//     again after a lost answer never mails it twice.
//
// The consumer is the scope's, which the window keeps across restarts (crewhost.go), so the daemon's
// cursor catches up on what was assigned while it was closed. A store this scope has never read
// would replay its whole retained log: there, assignments from before this process started are
// skipped (a resync's snapshot too), and the stores read are kept in <agentDir>/.crew-todos/<scope>
// once their history is behind the cursor.
//
// The same read tells the open buffers each task file a change moved, rewrote or removed, so a buffer
// on a moved task's file follows it (docs/decisions/editor.md#a-tasks-file-follows-its-task).
//
// It reads at each claim (a start, a reconnect) and at each todos.changed event. An assignment whose
// send has no outcome yet (a lost answer, a dropped connection) leaves its change unacked, and the
// feed reads again todoFeedRetry later.

const (
	// todoFeedPage is how many changes a read asks for at a time.
	todoFeedPage = 200
	// todoFeedSkew is how far before this process's start a change still counts as news: the
	// daemon's clock may run behind the window's, and the wire's times are whole seconds.
	todoFeedSkew = 5 * time.Second
	// NOTE: can't announce: a send with no outcome says nothing about when the daemon is back, so
	// the feed reads again after a fixed gap (a claim or a change reads sooner).
	todoFeedRetry = 30 * time.Second
)

// todoFeed is the window's consumer of the todo change log. Its fields are the loop's.
type todoFeed struct {
	h        *CrewHost
	dir      string    // <agentDir>/.crew-todos: the stores each scope's consumer has read
	start    time.Time // this process's: a store never read skips what was assigned before it
	polling  bool      // a read is running
	again    bool      // something asked for a read while one ran
	retrying bool      // a read again is set for todoFeedRetry
}

// todoFeedRead is what a read left for the loop: whether a send had no outcome, and the task files
// its changes moved, rewrote or removed, for the open buffers (todomove.go).
type todoFeedRead struct {
	retry bool
	files []TodoFileChange
}

// poll reads every store's changes, one read at a time: asked during a read, it reads once more
// after it. A window holding no scope reads nothing.
func (f *todoFeed) poll() {
	if f.polling {
		f.again = true
		return
	}
	scope, epoch, ok := f.h.held()
	if !ok {
		return
	}
	f.polling = true
	run, start := f.h.run, f.start
	f.h.c.Go(func(ctx context.Context) any { return f.read(ctx, scope, run, epoch, start) }, func(v any) {
		f.polling = false
		r, _ := v.(todoFeedRead)
		if len(r.files) > 0 && f.h.onTodoFiles != nil {
			f.h.onTodoFiles(r.files)
		}
		if r.retry && !f.retrying {
			f.retrying = true
			f.h.c.After(todoFeedRetry, func() { f.retrying = false; f.poll() })
		}
		if f.again {
			f.again = false
			f.poll()
		}
	})
}

// todoFeedOutcome is what became of one assignment: done (sent, or not the window's to send),
// or no outcome yet (its change stays unacked).
type todoFeedOutcome int

const (
	todoDone todoFeedOutcome = iota
	todoRetry
)

// todoFeedStore is one store a read goes through. Off the loop.
type todoFeedStore struct {
	id, path string
	at       map[string]any
	news     bool // never read by this scope: what was assigned before start is history
}

// read is poll's work, off the loop: every store the daemon knows, its changes after the scope's
// cursor delivered and acked.
func (f *todoFeed) read(ctx context.Context, scope, run string, epoch int64, start time.Time) todoFeedRead {
	v, err := f.h.c.Call(ctx, "todos.stores")
	if err != nil {
		return todoFeedRead{} // a daemon without todos, or one away: the next claim or change reads again
	}
	d := &todoDelivery{f: f, scope: scope, run: run, epoch: epoch}
	seenFile := filepath.Join(f.dir, agents.CrewFileName(scope))
	seen := readTodoSeen(seenFile)
	var out todoFeedRead
	added := false
	for _, e := range feature.AsList(v) {
		m := feature.AsMap(e)
		roots := feature.AsList(m["roots"])
		if len(roots) == 0 {
			continue
		}
		root, _ := roots[0].(string)
		s := todoFeedStore{id: feature.Str(m, "id"), path: feature.Str(m, "path"), at: map[string]any{"root": root}}
		if s.id == "" || root == "" {
			continue
		}
		s.news = !seen[s.id]
		outcome, past := d.store(ctx, s, start)
		out.files = append(out.files, d.files...)
		d.files = nil
		if outcome == todoRetry {
			out.retry = true
		}
		if past && !seen[s.id] {
			seen[s.id], added = true, true
		}
	}
	if added {
		writeTodoSeen(seenFile, seen) // unwritten, the next process skips that store's history again: nothing is sent twice
	}
	return out
}

// todoDelivery is one read's sending: the window's scope, run and epoch, and its own agents, asked
// of the crew once.
type todoDelivery struct {
	f     *todoFeed
	scope string
	run   string
	epoch int64
	own   map[string]bool  // the codenames of the crew profiles in the scope; nil until asked
	files []TodoFileChange // the store's task files its changes moved, rewrote or removed
}

// store reads one store's changes after the consumer's cursor and acks what it handled. past is
// whether the store's history (what a store never read skips) is behind the cursor now: a read
// that reached the head, or met a change made since start. Once it is, the store is kept as read,
// so a restart before a send asked again catches up on it rather than skipping it as history.
func (d *todoDelivery) store(ctx context.Context, s todoFeedStore, start time.Time) (outcome todoFeedOutcome, past bool) {
	consumer := "autodoc-window:" + d.scope
	call := d.f.h.c.Call
	ack := func(seq int64) bool {
		_, err := call(ctx, "todos.ack", s.at, consumer, seq)
		return err == nil
	}
	past = !s.news
	for {
		v, err := call(ctx, "todos.changes", s.at, consumer, int64(todoFeedPage), true)
		if err != nil {
			return todoDone, past
		}
		page := feature.AsMap(v)
		cursor := feature.Num(page, "cursor")
		if resync, _ := page["resync"].(bool); resync { // away past the daemon's silence: the snapshot stands for the log
			if s.news { // a store never read: its snapshot is history, acked unsent
				return todoDone, ack(cursor)
			}
			for _, r := range feature.AsList(page["snapshot"]) {
				row := feature.AsMap(r)
				key := fmt.Sprintf("todo-%s-r%d-%s", s.id, cursor, feature.Str(row, "id"))
				if d.deliver(ctx, s, feature.Str(row, "assignee"), feature.Str(row, "scope"), feature.Str(row, "by"), 0, feature.Str(row, "id"), "", key,
					"Sent again: the window was away too long to know what changed.") == todoRetry {
					return todoRetry, true
				}
			}
			ack(cursor)
			return todoDone, true
		}
		changes := feature.AsList(page["changes"])
		acked := int64(-1)
		for _, e := range changes {
			c := feature.AsMap(e)
			seq := feature.Num(c, "seq")
			old := s.news && beforeStart(feature.Str(c, "at"), start)
			if !old {
				past = true
				if from := feature.Str(c, "from_path"); from != "" { // a creation names no file a buffer could be on
					d.files = append(d.files, TodoFileChange{Store: s.path, From: from, To: feature.Str(c, "to_path"), Removed: feature.Str(c, "op") == "delete"})
				}
			}
			if feature.Str(c, "kind") == "assign" && !old {
				key := fmt.Sprintf("todo-%s-%d", s.id, seq)
				if d.deliver(ctx, s, feature.Str(c, "to"), feature.Str(c, "scope"), feature.Str(c, "by"), seq, feature.Str(c, "id"), feature.Str(c, "reason"), key, "") == todoRetry {
					if acked >= 0 {
						ack(acked)
					}
					return todoRetry, past
				}
			}
			acked = seq
		}
		if acked >= 0 && !ack(acked) {
			return todoDone, past
		}
		if len(changes) < todoFeedPage {
			return todoDone, true
		}
	}
}

// beforeStart reports whether a change made at at (the wire's RFC 3339) came before start, less the
// skew: one that says no time is history too.
func beforeStart(at string, start time.Time) bool {
	t, err := time.Parse(time.RFC3339, at)
	return err != nil || t.Before(start.Add(-todoFeedSkew))
}

// deliver mails one assignment to its assignee when it is one of the window's own agents and no
// window's panel made it (windowScopePrefix); otherwise it is done with, unsent. by is who made it, as its change (or
// a resync's row) says: "" for the user's surface, sent as the user's (inbox.send); an agent's, which
// the daemon sends from its maker (inbox.forward, by store and seq, or seq 0 and the task for a
// resync's row): docs/decisions/todos.md#an-assignment-says-who-made-it.
func (d *todoDelivery) deliver(ctx context.Context, s todoFeedStore, assignee, scope, by string, seq int64, id, reason, key, note string) todoFeedOutcome {
	codename, ok := strings.CutPrefix(assignee, AssigneePrefix)
	if !ok || codename == "" || strings.HasPrefix(scope, windowScopePrefix) { // not a window's agent, or a window's panel made it and hands it over
		return todoDone
	}
	if d.own == nil {
		own, err := d.ownAgents(ctx)
		if err != nil {
			return todoRetry
		}
		d.own = own
	}
	if !d.own[codename] {
		return todoDone
	}
	title, file := "", ""
	if v, err := d.f.h.c.Call(ctx, "todos.get", s.at, id); err == nil {
		t := feature.AsMap(v)
		title = feature.Str(t, "title")
		if p := feature.Str(t, "path"); p != "" && s.path != "" {
			file = filepath.Join(s.path, filepath.FromSlash(p))
		}
	}
	subject := "[todos] task assigned to you: " + cmp.Or(title, id)
	body := todoAssignedBody(id, title, file, reason, note)
	var err error
	if by == "" { // the user's surface made it: the user's mail
		_, err = d.f.h.c.Call(ctx, "inbox.send", d.scope, d.run, d.epoch, []any{codename}, body, key, agents.MessagePlain, subject, false)
	} else { // an agent made it: the daemon sends it from its maker, named by the change, never by the window
		_, err = d.f.h.c.Call(ctx, "inbox.forward", d.scope, d.run, d.epoch, s.id, seq, id, []any{codename}, body, key, agents.MessagePlain, subject)
	}
	switch {
	case err == nil:
		return todoDone
	case assignmentRefused(err): // nothing can be sent: an agent gone, a body too long, one sent before with other words
		return todoDone
	}
	return todoRetry
}

// assignmentRefused reports whether the daemon refused an assignment's mail for good.
func assignmentRefused(err error) bool {
	switch feature.Code(err) {
	case mail.CodeNoRecipient, mail.CodeTooLarge, inbox.CodeTooLarge, inbox.CodeKeyReused,
		golibrpc.CodeInvalidParams, golibrpc.CodeMethodNotFound:
		return true
	}
	return false
}

// ownAgents are the codenames of the crew profiles in the window's scope (crew.list).
func (d *todoDelivery) ownAgents(ctx context.Context) (map[string]bool, error) {
	v, err := d.f.h.c.Call(ctx, "crew.list")
	if err != nil {
		return nil, err
	}
	own := map[string]bool{}
	for _, e := range feature.AsList(v) {
		if m := feature.AsMap(e); feature.Str(m, "scope") == d.scope {
			own[feature.Str(m, "codename")] = true
		}
	}
	return own, nil
}

// todoAssignedBody is the assignment's mail: it states the assignment (todoAssigned), not who made it
// (the user in Neovim or AutoDoc, or a peer managing an epic's workload: the store doesn't know which),
// names the task, and quotes the reason line by line as the task's note, never as the mail's own
// words. auto-core's notifier writes the same text, word for word.
func todoAssignedBody(id, title, file, reason, note string) string {
	var b strings.Builder
	b.WriteString(todoAssigned + "\n\n")
	fmt.Fprintf(&b, "  id        : %s\n", id)
	fmt.Fprintf(&b, "  title     : %s\n", cmp.Or(title, "(untitled)"))
	fmt.Fprintf(&b, "  file_path : %s", cmp.Or(file, "(unknown)"))
	if note != "" {
		b.WriteString("\n\n" + note)
	}
	if reason != "" {
		b.WriteString("\n\nNote:")
		for _, line := range strings.Split(strings.ReplaceAll(reason, "\r\n", "\n"), "\n") {
			b.WriteString("\n  > " + strings.TrimRight(line, "\r"))
		}
	}
	return b.String()
}

// todoAssigned heads every assignment the feed mails.
const todoAssigned = "You've been assigned a new task."

// readTodoSeen is the stores a scope's consumer has read, from its file; none when it can't be read.
func readTodoSeen(file string) map[string]bool {
	seen := map[string]bool{}
	b, err := os.ReadFile(file)
	if err != nil {
		return seen
	}
	var ids []string
	if json.Unmarshal(b, &ids) == nil {
		for _, id := range ids {
			seen[id] = true
		}
	}
	return seen
}

// writeTodoSeen keeps the stores a scope's consumer has read.
func writeTodoSeen(file string, seen map[string]bool) {
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	b, _ := json.Marshal(ids)
	if os.MkdirAll(filepath.Dir(file), 0o700) == nil {
		_ = agents.WritePrivate(file, b)
	}
}

// AssigneePrefix is an AutoDoc agent's assignee: autodoc:<codename>, never AutoVim's agent:<name>.
const AssigneePrefix = "autodoc:"

// TodoFileChange is a change of the todo change log as the open buffers take it: a task's file
// moved (from → to), rewritten in place (to == from), or removed (removed, to ""), its paths
// relative to the store at store.
type TodoFileChange struct {
	Store, From, To string
	Removed         bool
}
