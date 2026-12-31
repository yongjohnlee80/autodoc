package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yongjohnlee80/golib/dao"
	"github.com/yongjohnlee80/golib/errs"
)

// WORK SESSIONS — the agents and terminals somebody works with, kept together in a process that
// outlives its windows (docs/decisions/sessions.md), and what happened to each. The process is the
// session; these rows are what is known of it, also after it ended.

// A work session's states.
const (
	WorkLive  = "live"
	WorkEnded = "ended"
	WorkLost  = "lost" // its process went without saying so
)

// What a work session's events say. Any other word is kept as it is.
const (
	WorkMade     = "made"
	WorkAttached = "attached" // a window came
	WorkDetached = "detached" // it went
	WorkOver     = "ended"    // detail is why
)

// The bounds of what is kept. A text past its bound is refused, never cut.
const (
	MaxWorkText   = 512       // bytes: an id, a name (but for its number, freeWorkName), a folder's name aside
	MaxWorkFolder = 4096      // bytes: a path
	MaxWorkLayout = 256 << 10 // bytes
	MaxWorkEvents = 500       // events in one report
)

// ErrWorkSession is a report or a change that can't be kept: a text missing, too long or not text, or
// a session of another product's.
var ErrWorkSession = errs.Sentinel(errs.ErrInvalidArgument, "store: a session needs an id, a product and texts within their bounds")

// ErrNoWorkSession is a session that isn't known.
var ErrNoWorkSession = errs.Sentinel(errs.ErrPrecondition, "store: no such session")

// ReportWorkSession keeps what a session's process says: s as it is now, and the events that happened,
// each with its number. One kept already is not kept twice, so a report whose answer was lost is sent
// again as it was. s makes the row; after that its name is the user's and is not taken from s. It
// answers the highest number taken, which the process needs send no more: it is the session's, so that an
// event that was taken and has gone since (PruneWorkEvents) doesn't come back with a late report.
func (s *Store) ReportWorkSession(ctx context.Context, w WorkSession, events []WorkEvent) (int64, error) {
	if !workOK(w, events) {
		return 0, ErrWorkSession
	}
	events = slices.Clone(events)
	slices.SortFunc(events, func(a, b WorkEvent) int { return int(min(max(a.No-b.No, -1), 1)) })
	var last int64
	err := s.Write(ctx, func(tx *Tx) error {
		row, err := workOf(tx, w.ID)
		switch {
		case errors.Is(err, ErrNoWorkSession):
			row = w
			row.State, row.Ended, row.Why, row.Layout, row.LastEvent = WorkLive, nil, "", "", 0
			row.LastAttached = max(w.LastAttached, w.Created)
			if row.Name, err = freeWorkName(tx, w.Product, w.Name); err != nil {
				return err
			}
		case err != nil:
			return err
		case row.Product != w.Product, row.Created != w.Created: // an id that is used again is another session's
			return ErrWorkSession
		}
		row.WorkspaceUID, row.Workspace, row.Folder, row.Scope, row.Proc = w.WorkspaceUID, w.Workspace, w.Folder, w.Scope, w.Proc
		last = row.LastEvent
		if row.State == WorkLost { // it speaks: it was taken for lost
			row.State, row.Ended, row.Why = WorkLive, nil, ""
		}
		for _, e := range events {
			if e.No <= last {
				continue
			}
			last = e.No
			switch e.What {
			case WorkAttached, WorkDetached:
				row.LastAttached = max(row.LastAttached, e.At)
			case WorkOver:
				at := e.At
				row.State, row.Ended, row.Why = WorkEnded, &at, e.Detail
			}
			if err := tx.t.workEvents.On(tx.tx).Set(WorkEventSession, w.ID).Set(WorkEventNo, e.No).Set(WorkEventAt, e.At).
				Set(WorkEventWhat, e.What).Set(WorkEventWho, e.Who).Set(WorkEventDetail, e.Detail).Upsert(); err != nil {
				return err
			}
		}
		row.LastEvent = last
		return putWork(tx, row)
	})
	return last, err
}

// LoseWorkSession says that a live session's process is gone: found at at, for why. One that isn't
// live is left as it is.
func (s *Store) LoseWorkSession(ctx context.Context, id string, at int64, why string) error {
	return s.changeWork(ctx, id, func(w *WorkSession) {
		if w.State == WorkLive {
			w.State, w.Ended, w.Why = WorkLost, &at, why
		}
	})
}

// RenameWorkSession gives a session the user's name.
func (s *Store) RenameWorkSession(ctx context.Context, id, name string) error {
	if name = strings.TrimSpace(name); !workText(name, MaxWorkText, true) || strings.ContainsAny(name, "\n\r\t") {
		return ErrWorkSession
	}
	return s.changeWork(ctx, id, func(w *WorkSession) { w.Name = name })
}

// LayWorkSession keeps what was open in a session and where.
func (s *Store) LayWorkSession(ctx context.Context, id, layout string) error {
	if !workText(layout, MaxWorkLayout, false) {
		return ErrWorkSession
	}
	return s.changeWork(ctx, id, func(w *WorkSession) { w.Layout = layout })
}

func (s *Store) changeWork(ctx context.Context, id string, fn func(*WorkSession)) error {
	return s.Write(ctx, func(tx *Tx) error {
		w, err := workOf(tx, id)
		if err != nil {
			return err
		}
		fn(&w)
		return putWork(tx, w)
	})
}

// WorkSessions are product's sessions: every live one, then at most limit of the others, each part the
// last used first.
func (s *Store) WorkSessions(ctx context.Context, product string, limit uint64) ([]WorkSession, error) {
	out := []WorkSession{}
	err := s.Read(ctx, func(tx *Tx) error {
		for _, state := range []string{WorkLive, ""} {
			q := tx.t.works.On(tx.tx).With(WorkProduct, product).OrderBy(dao.Desc(ByUse))
			if state == WorkLive {
				q = q.With(WorkState, WorkLive)
			} else {
				q = q.WithPredicate(dao.NotIn(`"work_session"."state"`, []any{WorkLive})).Limit(limit)
			}
			rows, err := q.Select()
			if err != nil {
				return err
			}
			for _, r := range rows {
				out = append(out, *r)
			}
		}
		return nil
	})
	return out, err
}

// WorkSession is session id with its events, the first first.
func (s *Store) WorkSession(ctx context.Context, id string) (WorkSession, []WorkEvent, error) {
	var w WorkSession
	events := []WorkEvent{}
	err := s.Read(ctx, func(tx *Tx) (err error) {
		if w, err = workOf(tx, id); err != nil {
			return err
		}
		rows, err := tx.t.workEvents.On(tx.tx).With(WorkEventSession, id).OrderBy(dao.Asc(ByKey)).Select()
		for _, r := range rows {
			events = append(events, *r)
		}
		return err
	})
	return w, events, err
}

// PruneWorkEvents deletes the events that happened before before, but none of a live session's. The
// sessions themselves are kept for good.
func (s *Store) PruneWorkEvents(ctx context.Context, before int64) error {
	return s.Write(ctx, func(tx *Tx) error {
		live, err := tx.t.works.On(tx.tx).With(WorkState, WorkLive).Select(WorkID)
		if err != nil {
			return err
		}
		q := tx.t.workEvents.On(tx.tx).WithPredicate(dao.Lt(`"work_session_event"."at"`, before))
		if len(live) > 0 { // a handful: each is a process of the user's
			ids := make([]any, len(live))
			for i, w := range live {
				ids[i] = w.ID
			}
			q = q.WithPredicate(dao.NotIn(`"work_session_event"."session"`, ids))
		}
		return q.Delete()
	})
}

// freeWorkName is name, or, when a session of product's has it, name with the next number that none has:
// two made in one minute are told apart, by the user and by autodoc session.
func freeWorkName(tx *Tx, product, name string) (string, error) {
	for n := 1; ; n++ {
		free := name
		if n > 1 {
			free = fmt.Sprintf("%s (%d)", name, n)
		}
		rows, err := tx.t.works.On(tx.tx).With(WorkProduct, product).With(WorkName, free).Limit(1).Select(WorkID)
		if err != nil || len(rows) == 0 {
			return free, err
		}
	}
}

func workOf(tx *Tx, id string) (WorkSession, error) {
	w, err := tx.t.works.On(tx.tx).With(WorkID, id).Get()
	if errors.Is(err, dao.ErrNoRows) {
		return WorkSession{}, ErrNoWorkSession
	}
	if err != nil {
		return WorkSession{}, err
	}
	return *w, nil
}

func putWork(tx *Tx, w WorkSession) error {
	return tx.t.works.On(tx.tx).Set(WorkID, w.ID).Set(WorkName, w.Name).Set(WorkProduct, w.Product).Set(WorkWorkspaceUID, w.WorkspaceUID).
		Set(WorkWorkspace, w.Workspace).Set(WorkFolder, w.Folder).Set(WorkScope, w.Scope).Set(WorkProc, w.Proc).Set(WorkState, w.State).Set(WorkCreated, w.Created).
		Set(WorkLastAttached, w.LastAttached).Set(WorkEndedAt, w.Ended).Set(WorkWhy, w.Why).Set(WorkLayout, w.Layout).
		Set(WorkLastEvent, w.LastEvent).Upsert()
}

// workText is a text both engines keep (grantText), which may be empty unless it is needed.
func workText(s string, limit int, needed bool) bool {
	return (s != "" || !needed) && len(s) <= limit && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func workOK(w WorkSession, events []WorkEvent) bool {
	ok := workText(w.ID, MaxWorkText, true) && workText(w.Name, MaxWorkText, true) && workText(w.Product, MaxGrantProduct, true) &&
		workText(w.WorkspaceUID, MaxWorkText, false) && workText(w.Workspace, MaxWorkText, false) && workText(w.Folder, MaxWorkFolder, false) &&
		workText(w.Scope, MaxWorkText, false) && workText(w.Proc, MaxWorkText, false) && w.Created > 0 && len(events) <= MaxWorkEvents
	for _, e := range events {
		ok = ok && e.No > 0 && e.At > 0 && workText(e.What, MaxGrantCapability, true) && workText(e.Who, MaxWorkText, false) && workText(e.Detail, MaxWorkFolder, false)
	}
	return ok
}
