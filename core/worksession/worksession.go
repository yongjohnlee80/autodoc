// Package worksession is the daemon's part of work sessions (docs/decisions/sessions.md): what is known
// of each, live or over, for the list, the history and the next window. The session itself is a process
// of its own (internal/sessionhost), which reports here; nothing here starts or ends one.
package worksession

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/store"
)

// Protocol is the protocol the session verbs arrive in (rpc's Protocol 60).
const Protocol = 60

// CodeNoSession is a session that isn't known.
const CodeNoSession int64 = -32140

// ListedOver is how many sessions that are over a list has when it isn't said.
const ListedOver = 100

// Store is what the module keeps its sessions in (*store.Store).
type Store interface {
	ReportWorkSession(ctx context.Context, w store.WorkSession, events []store.WorkEvent) (int64, error)
	LoseWorkSession(ctx context.Context, id string, at int64, why string) error
	RenameWorkSession(ctx context.Context, id, name string) error
	LayWorkSession(ctx context.Context, id, layout string) error
	WorkSessions(ctx context.Context, product string, limit uint64) ([]store.WorkSession, error)
	WorkSession(ctx context.Context, id string) (store.WorkSession, []store.WorkEvent, error)
	PruneWorkEvents(ctx context.Context, before int64) error
}

// Manager is the module.
type Manager struct {
	st   Store
	gone func(proc string) bool // whether a process is known to be dead
	now  func() time.Time
}

// New is the module on st; gone says whether the process a reference names is known to be dead
// (crew.ProcGone).
func New(st Store, gone func(string) bool) *Manager {
	return &Manager{st: st, gone: gone, now: time.Now}
}

// WhyLost is what a lost session's why says.
const WhyLost = "its process is gone"

// List is product's sessions, live ones first. A live one whose process is known to be dead is lost, and
// is kept so from now on.
func (m *Manager) List(ctx context.Context, product string, over int64) ([]store.WorkSession, error) {
	if over <= 0 || over > 1000 {
		over = ListedOver
	}
	l, err := m.st.WorkSessions(ctx, product, uint64(over))
	if err != nil {
		return nil, err
	}
	lost := false
	for _, w := range l {
		if w.State == store.WorkLive && m.gone(w.Proc) {
			if err := m.st.LoseWorkSession(ctx, w.ID, m.now().UnixNano(), WhyLost); err != nil {
				return nil, err
			}
			lost = true
		}
	}
	if lost {
		return m.st.WorkSessions(ctx, product, uint64(over))
	}
	return l, nil
}

// Sweep deletes the events older than keep, but for live sessions'.
func (m *Manager) Sweep(ctx context.Context, keep time.Duration) error {
	return m.st.PruneWorkEvents(ctx, m.now().Add(-keep).UnixNano())
}

// Name is the module's: its verbs are session.*.
func (m *Manager) Name() string { return "session" }

// Errors are what the verbs may answer besides invalid params.
func (m *Manager) Errors() []module.PublicError {
	return []module.PublicError{{Err: store.ErrNoWorkSession, Code: CodeNoSession, Name: "session.not_found", Message: "no such session",
		Next: "list them: session.list"}}
}

type (
	// reportSession is a session as its process says it: the row's own columns are the daemon's.
	reportSession struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Product      string `json:"product"`
		WorkspaceUID string `json:"workspace_uid"`
		Workspace    string `json:"workspace"`
		Folder       string `json:"folder"`
		Scope        string `json:"scope"`
		Proc         string `json:"proc"`
		Created      int64  `json:"created"`
	}
	reportParams struct {
		Session reportSession `param:"session" doc:"{id, name, product, workspace_uid?, workspace?, folder?, scope?, proc?, created}: its name is kept from its first report alone; proc is its process's reference, as crew.claim's; created is Unix nanoseconds"`
		Events  eventList     `param:"events" doc:"at most 500 of {no, at, what, who?, detail?}: no rises from 1, and one kept already is not kept twice"`
	}
	listParams struct {
		Product string `param:"product"`
		Over    int64  `param:"over,optional" doc:"how many that are over, at most 1000; 100 when absent"`
	}
	idParams struct {
		ID string `param:"id"`
	}
	renameParams struct {
		ID   string `param:"id"`
		Name string `param:"name"`
	}
	layoutParams struct {
		ID     string `param:"id"`
		Layout string `param:"layout" doc:"what is open and where, as the product writes it; at most 256 KiB"`
	}
	reported struct {
		Last int64 `json:"last"`
	}
	history struct {
		Session store.WorkSession `json:"session"`
		Events  []store.WorkEvent `json:"events"`
	}
)

// eventList is a report's events.
type eventList []store.WorkEvent

// ParamType is the wire's name for it.
func (*eventList) ParamType() string { return "[]map" }

// DecodeParam reads it.
func (l *eventList) DecodeParam(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return module.ErrInvalidParams
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode((*[]store.WorkEvent)(l)); err != nil {
		return module.ErrInvalidParams
	}
	return nil
}

// kept is err as the wire has it: what can't be kept is an invalid param.
func kept(err error) error {
	if errors.Is(err, store.ErrWorkSession) {
		return fmt.Errorf("%w: %w", module.ErrInvalidParams, err)
	}
	return err
}

// Verbs are the module's: for the user's surfaces and the sessions' processes, on this machine.
func (m *Manager) Verbs() []module.Verb {
	verb := func(name, result, doc string, effect module.Effect, codes ...int64) module.Contract {
		return module.Contract{Verb: name, Since: Protocol, Scope: module.ScopeLocalPeer, Audience: module.AudienceUser, Effect: effect,
			Result: result, Errors: codes, Doc: doc}
	}
	return []module.Verb{
		module.Handle(verb("session.report", "{last}", "What a work session's process says of it: what it is now, and what happened. last is the highest event kept: it needs no sending again.", module.EffectWrite),
			func(ctx context.Context, p reportParams) (reported, error) {
				w := p.Session
				last, err := m.st.ReportWorkSession(ctx, store.WorkSession{ID: w.ID, Name: w.Name, Product: w.Product, WorkspaceUID: w.WorkspaceUID,
					Workspace: w.Workspace, Folder: w.Folder, Scope: w.Scope, Proc: w.Proc, Created: w.Created}, p.Events)
				return reported{last}, kept(err)
			}),
		module.Handle(verb("session.list", "[{id, name, product, workspace_uid, workspace, folder, scope, state, created, last_attached, ended?, why?, layout?}]",
			"A product's work sessions: every live one first, then those that ended or were lost, the last used first.", module.EffectRead),
			func(ctx context.Context, p listParams) ([]store.WorkSession, error) {
				return m.List(ctx, p.Product, p.Over)
			}),
		module.Handle(verb("session.history", "{session, events[{no, at, what, who?, detail?}]}", "One work session, and what happened in it.", module.EffectRead, CodeNoSession),
			func(ctx context.Context, p idParams) (history, error) {
				w, events, err := m.st.WorkSession(ctx, p.ID)
				return history{w, events}, err
			}),
		module.Handle(verb("session.rename", "{}", "Give a work session the user's name.", module.EffectWrite, CodeNoSession),
			func(ctx context.Context, p renameParams) (struct{}, error) {
				return struct{}{}, kept(m.st.RenameWorkSession(ctx, p.ID, p.Name))
			}),
		module.Handle(verb("session.layout", "{}", "Keep what is open in a work session, and where.", module.EffectWrite, CodeNoSession),
			func(ctx context.Context, p layoutParams) (struct{}, error) {
				return struct{}{}, kept(m.st.LayWorkSession(ctx, p.ID, p.Layout))
			}),
	}
}
