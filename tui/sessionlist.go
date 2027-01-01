package tui

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/worksession"
	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
)

// THE LIST OF SESSIONS — Go › Sessions…, a feature of its own (docs/decisions/sessions.md): the live
// ones first, then those that are over, with what happened in the one under the cursor. Open leaves
// this window's session, live when something runs in it, and starts AutoDoc again in the chosen one
// (RelaunchIn); Rename and End are for any.

// EnvSessionNext is the session that a relaunched AutoDoc opens, over the flags it was started with.
const EnvSessionNext = "AUTODOC_SESSION_NEXT"

// RelaunchIn is ErrRelaunch, into the session of that id; or into a new one that opens what From had open,
// and starts its agents when Agents says so.
// Session may be FreshSession, a new one in Folder.
type RelaunchIn struct {
	Session string
	From    string
	Agents  bool
	// Folder is the one that another program's session is in, "" for none and for AutoDoc's.
	Folder string
}

// Next is it as EnvSessionNext says it, and ReadNext reads that.
func (r RelaunchIn) Next() string {
	s := r.Session
	switch {
	case r.From != "" && r.Agents:
		s = "again:" + r.From
	case r.From != "":
		s = "files:" + r.From
	}
	if r.Folder != "" {
		s += " " + r.Folder // an id has no space
	}
	return s
}

func ReadNext(s string) RelaunchIn {
	s, folder, _ := strings.Cut(s, " ")
	if id, ok := strings.CutPrefix(s, "again:"); ok {
		return RelaunchIn{From: id, Agents: true, Folder: folder}
	}
	if id, ok := strings.CutPrefix(s, "files:"); ok {
		return RelaunchIn{From: id, Folder: folder}
	}
	return RelaunchIn{Session: s, Folder: folder}
}

func (RelaunchIn) Error() string        { return ErrRelaunch.Error() }
func (RelaunchIn) Is(target error) bool { return target == ErrRelaunch }

// renameWait is how long a rename waits for the daemon to know a session that was empty until then.
const renameWait = 5 * time.Second

// historyShown is how many of a session's events the list shows, the latest.
const historyShown = 8

// sessionStates and sessionEvents are the texts of a session's states and events. An event that has
// none, a later version's, is shown as it is.
var (
	sessionStates = map[string]string{
		store.WorkLive:  "autodoc.crew.session_state_live",
		store.WorkEnded: "autodoc.crew.session_state_ended",
		store.WorkLost:  "autodoc.crew.session_state_lost",
	}
	sessionEvents = map[string]string{
		store.WorkMade:      "autodoc.crew.session_event_made",
		store.WorkAttached:  "autodoc.crew.session_event_attached",
		store.WorkDetached:  "autodoc.crew.session_event_detached",
		store.WorkOver:      "autodoc.crew.session_event_ended",
		"agent_started":     "autodoc.crew.session_event_agent_started",
		"agent_ended":       "autodoc.crew.session_event_agent_ended",
		"terminal_started":  "autodoc.crew.session_event_terminal_started",
		"terminal_ended":    "autodoc.crew.session_event_terminal_ended",
		"workspace_changed": "autodoc.crew.session_event_workspace_changed",
	}
)

type sessionList struct {
	h      *Host
	rows   *feature.Rows[store.WorkSession]
	seq    uint64 // the listing asked last
	detail uint64 // the history asked last
	cursor int
	naming string // the id of the session that is being renamed
	start  bool   // it is asked as AutoDoc starts: the live ones, and a new one

	layered int  // how often it was put away for a dialog beneath it, and not heard of yet
	unasked bool // that is to be asked, and no daemon has answered yet which are live
}

func newSessionList(h *Host) *sessionList {
	l := &sessionList{h: h}
	// a row without an id is the new session, as AutoDoc starts
	l.rows = feature.NewRows(tuidecl.NewListModel("key", "name", "workspace", "state", "last"), func(_ int, w store.WorkSession) feature.RowOf {
		if w.ID == "" {
			return feature.RowOf{"key": "", "name": "+ " + h.tr("autodoc.crew.session_new"), "workspace": "", "state": "", "last": ""}
		}
		state := h.tr(sessionStates[w.State])
		if h.ownSession(w.ID) {
			state = h.tr("autodoc.crew.session_state_here")
		}
		return feature.RowOf{"key": w.ID, "name": w.Name, "workspace": h.whereOf(w), "state": state, "last": sessionTime(w.LastAttached)}
	})
	return l
}

func sessionTime(at int64) string { return time.Unix(0, at).Format("2006-01-02 15:04") }

// whereOf is where w is: in a project's folder, or in a workspace.
func (h *Host) whereOf(w store.WorkSession) string {
	if !h.product.hasProjects() || w.Folder == "" {
		return w.Workspace
	}
	return filepath.Base(w.Folder)
}

func (*sessionList) Name() string { return "sessionList" }

func (l *sessionList) State() map[string]any {
	return map[string]any{"App.sessions": l.rows.Model(), "App.sessionsTitle": "", "App.sessionsDetail": "", "App.sessionsStatus": "", "App.sessionRenameText": ""}
}

func (l *sessionList) Commands() map[string]feature.Command {
	return map[string]feature.Command{
		"App.openSessions":   feature.None(l.open),
		"App.sessionsClosed": feature.None(l.closed),
		"App.sessionShown":   feature.OneNumber("a row", l.show),
		"App.sessionOpen":    feature.OneNumber("a row", l.enter),
		"App.sessionRename":  feature.OneNumber("a row", l.rename),
		"App.sessionNamed":   feature.OneString("a name", l.named),
		"App.sessionEnd":     feature.OneNumber("a row", l.end),
	}
}

func (l *sessionList) Catalog() []feature.Entry {
	what := "the sessions: agents and terminals that go on without a window"
	if l.h.crewless() {
		what = "the sessions: terminals that go on without a window"
	}
	e := feature.Builtin("session.list", what, "App.openSessions()", l.open)
	e.Verb = "sessions"
	return []feature.Entry{e}
}

func (l *sessionList) open() {
	l.start = false
	l.h.set("App.sessionsTitle", l.h.tr("autodoc.dialog.sessions.title"))
	l.opened()
}

// atStart asks which session to open, when one is live besides the new one this window has: that one
// goes on, or, when another is chosen, ends as nothing runs in it. With none live nothing is asked.
func (l *sessionList) atStart() {
	l.unasked = true
	do(l.h, func(ctx context.Context) feature.AnswerOf[[]store.WorkSession] {
		return feature.Answered(l.h.sessionsKnown(ctx))
	}, func(a feature.AnswerOf[[]store.WorkSession]) {
		if a.Err() != nil || !l.unasked { // an error is the list's to say, once asked for
			return
		}
		if l.unasked = false; l.h.sessionInUse() || len(l.offered(a.Value)) < 2 {
			return
		}
		l.start = true
		l.h.set("App.sessionsTitle", l.h.tr("autodoc.crew.session_open_title"))
		l.opened()
	})
}

// offered are the sessions offered as AutoDoc starts: those that are live, and a new one.
func (l *sessionList) offered(all []store.WorkSession) []store.WorkSession {
	out := slices.DeleteFunc(slices.Clone(all), func(w store.WorkSession) bool {
		return w.State != store.WorkLive || l.h.ownSession(w.ID)
	})
	return append(out, store.WorkSession{})
}

// closed is the list, or the question, closed in any way: the question is answered then.
func (l *sessionList) closed() {
	if l.layered > 0 {
		l.layered--
		return
	}
	l.start = false
}

// connected asks what could not be asked before there was a daemon: a window without a crew has its session
// before it has one. Once the session is used the user has gone on without.
func (l *sessionList) connected() {
	if l.unasked && !l.h.sessionInUse() {
		l.atStart()
	}
}

func (l *sessionList) opened() {
	l.cursor = 0
	l.h.set("App.sessionsDetail", "")
	l.h.set("App.sessionsStatus", l.h.tr("autodoc.crew.sessions_listing"))
	l.load()
	l.h.open("sessions")
}

// readAnswer reads a verb's answer into out.
func readAnswer(v, out any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// sessionsKnown asks the daemon for the sessions, the live ones first; what a session that is gone had
// not told is told before.
func (h *Host) sessionsKnown(ctx context.Context) ([]store.WorkSession, error) {
	if h.sessionDir != "" {
		_ = sessionhost.ReportLeft(ctx, h.sessionDir, h.session) // tried again at the next listing
	}
	v, err := h.session.Call(ctx, "session.list", h.programName())
	if err != nil {
		return nil, err
	}
	var out []store.WorkSession
	if err := readAnswer(v, &out); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b store.WorkSession) int {
		live := func(w store.WorkSession) int {
			if w.State == store.WorkLive {
				return 0
			}
			return 1
		}
		return live(a) - live(b)
	})
	return out, nil
}

// programName is the program whose sessions this window lists: AutoDoc's or another's own.
func (h *Host) programName() string {
	if h.product != nil {
		return h.product.Name
	}
	return agents.HostProduct
}

// ownRow is this window's session, which the daemon isn't told of while it is empty; nil for none.
func (h *Host) ownRow() *store.WorkSession {
	if h.work == nil || !h.ownSession(h.work.ID()) {
		return nil
	}
	return &store.WorkSession{ID: h.work.ID(), Product: h.programName(), Name: h.sessionName, Workspace: h.ws, WorkspaceUID: h.wsUID, Folder: h.sessionFolder(),
		State: store.WorkLive, LastAttached: time.Now().UnixNano()}
}

func (l *sessionList) load() {
	l.seq++
	seq := l.seq
	do(l.h, func(ctx context.Context) feature.AnswerOf[[]store.WorkSession] {
		return feature.Answered(l.h.sessionsKnown(ctx))
	}, func(a feature.AnswerOf[[]store.WorkSession]) {
		switch {
		case seq != l.seq:
			return
		case a.Err() != nil:
			l.h.set("App.sessionsStatus", a.Err().Error())
			return
		}
		if l.start {
			a.Value = l.offered(a.Value)
		} else if own := l.h.ownRow(); own != nil && !slices.ContainsFunc(a.Value, func(w store.WorkSession) bool { return w.ID == own.ID }) {
			a.Value = append([]store.WorkSession{*own}, a.Value...)
		}
		l.rows.Reset(a.Value)
		status := ""
		if len(a.Value) == 0 {
			status = l.h.tr("autodoc.crew.sessions_none")
		}
		l.h.set("App.sessionsStatus", status)
		l.show(min(l.cursor, max(len(a.Value)-1, 0)))
	})
}

// show tells what happened in the session of row i.
func (l *sessionList) show(i int) {
	l.detail++
	seq := l.detail
	w, ok := l.rows.At(i)
	if ok {
		l.cursor = i
	}
	if !ok || w.ID == "" {
		l.h.set("App.sessionsDetail", "")
		return
	}
	do(l.h, func(ctx context.Context) feature.AnswerOf[[]store.WorkEvent] {
		v, err := l.h.session.Call(ctx, "session.history", w.ID)
		var h struct{ Events []store.WorkEvent }
		if err == nil {
			err = readAnswer(v, &h)
		}
		return feature.Answered(h.Events, err)
	}, func(a feature.AnswerOf[[]store.WorkEvent]) {
		if seq != l.detail {
			return
		}
		if a.Err() != nil && feature.Code(a.Err()) != worksession.CodeNoSession { // an empty one of this window's has no history
			l.h.set("App.sessionsDetail", a.Err().Error())
			return
		}
		l.h.set("App.sessionsDetail", l.told(w, a.Value))
	})
}

// told is the last of the events, a line each.
func (l *sessionList) told(w store.WorkSession, events []store.WorkEvent) string {
	var lines []string
	for _, e := range events[max(len(events)-historyShown, 0):] {
		what := strings.ReplaceAll(e.What, "_", " ")
		if id := sessionEvents[e.What]; id != "" {
			what = l.h.tr(id)
		}
		lines = append(lines, sessionTime(e.At)+"  "+strings.Join(strings.Fields(what+" "+e.Who+" "+e.Detail), " "))
	}
	if w.State == store.WorkLost && w.Ended != nil {
		lines = append(lines, sessionTime(*w.Ended)+"  "+l.h.tr("autodoc.crew.session_state_lost")+": "+w.Why)
	}
	return strings.Join(lines, "\n")
}

// enter leaves this window's session for that of row i.
func (l *sessionList) enter(i int) {
	w, ok := l.rows.At(i)
	switch {
	case !ok:
		return
	case w.ID == "": // the new one, which this window has
		l.h.closeDialog("sessions")
		return
	case w.State != store.WorkLive:
		l.again(w)
		return
	case l.h.ownSession(w.ID):
		l.h.closeDialog("sessions")
		return
	}
	l.leaveFor(w.ID, sessionFrom{}, w.Folder)
}

// leaveFor starts the program again in session id, or in a new one made from another, in its folder.
func (l *sessionList) leaveFor(id string, from sessionFrom, folder string) {
	l.leave(id, from, folder, func() bool { return true })
}

// leave is leaveFor while still says so: the unsaved files are asked about first, and the user may have
// chosen otherwise by then.
func (l *sessionList) leave(id string, from sessionFrom, folder string, still func() bool) {
	l.h.closeDialog("sessions")
	l.h.guardAll(l.h.askBefore("quit"), func() {
		if !still() {
			return
		}
		if l.h.work != nil && l.h.ownSession(l.h.work.ID()) && len(l.h.runningInSession()) == 0 {
			l.h.work.end() // as at quitting: nothing runs, so nothing is kept
		}
		l.h.nextSession, l.h.nextFrom, l.h.nextFolder = id, from, folder
		l.h.relaunching.Store(true)
		l.h.p.Quit()
	})
}

// again asks how to open w, which is over: its files, with its agents started anew or without.
func (l *sessionList) again(w store.WorkSession) {
	if l.h.crewless() {
		l.h.ask(feature.Question{
			Title: l.h.tr("autodoc.crew.session_again_title"),
			Text:  l.h.trf("autodoc.crew.session_again_text_plain", w.Name),
			Yes:   l.h.tr("autodoc.dialog.sessions.open"),
			No:    l.h.tr("autodoc.crew.session_quit_cancel"),
			OnYes: func() { l.leaveFor("", sessionFrom{id: w.ID}, w.Folder) },
		})
		return
	}
	l.h.ask(feature.Question{
		Title:   l.h.tr("autodoc.crew.session_again_title"),
		Text:    l.h.trf("autodoc.crew.session_again_text", w.Name),
		Yes:     l.h.tr("autodoc.crew.session_again_start"),
		Other:   l.h.tr("autodoc.crew.session_again_files"),
		No:      l.h.tr("autodoc.crew.session_quit_cancel"),
		OnYes:   func() { l.leaveFor("", sessionFrom{id: w.ID, agents: true}, "") },
		OnOther: func() { l.leaveFor("", sessionFrom{id: w.ID}, "") },
	})
}

func (l *sessionList) rename(i int) {
	w, ok := l.rows.At(i)
	if !ok || w.ID == "" {
		return
	}
	l.naming = w.ID
	l.h.set("App.sessionRenameText", w.Name)
	l.h.open("sessionRename")
}

func (l *sessionList) named(name string) {
	id, name := l.naming, strings.TrimSpace(name)
	l.h.closeDialog("sessionRename")
	if id == "" || name == "" {
		return
	}
	l.naming = ""
	if l.h.ownSession(id) {
		l.h.useSession() // a name is worth keeping
	}
	do(l.h, func(ctx context.Context) feature.AnswerOf[string] {
		_, err := l.h.session.Call(ctx, "session.rename", id, name)
		for end := time.Now().Add(renameWait); feature.Code(err) == worksession.CodeNoSession && time.Now().Before(end); {
			// NOTE: can't announce: the session's process tells the daemon of it, and this window hears nothing
			<-time.After(100 * time.Millisecond)
			_, err = l.h.session.Call(ctx, "session.rename", id, name)
		}
		return feature.Answered(name, err)
	}, func(a feature.AnswerOf[string]) {
		if a.Err() != nil {
			l.h.set("App.sessionsStatus", a.Err().Error())
			return
		}
		if l.h.ownSession(id) {
			l.h.nameSession(name)
		}
		l.load()
	})
}

// end ends the session of row i, asked first. This window's own ends with the window.
func (l *sessionList) end(i int) {
	w, ok := l.rows.At(i)
	switch {
	case !ok, w.ID == "":
		return
	case w.State != store.WorkLive:
		l.h.set("App.sessionsStatus", l.h.tr("autodoc.crew.session_is_over"))
		return
	}
	own := l.h.ownSession(w.ID)
	text := l.h.plain("autodoc.crew.session_end_text", "autodoc.crew.session_end_text_plain")
	if own {
		text = l.h.plain("autodoc.crew.session_end_here_text", "autodoc.crew.session_end_here_text_plain")
	}
	l.h.ask(feature.Question{
		Title: l.h.trf("autodoc.crew.session_end_title", w.Name),
		Text:  l.h.tr(text),
		Yes:   l.h.tr("autodoc.crew.session_quit_end"),
		No:    l.h.tr("autodoc.crew.session_quit_cancel"),
		OnYes: func() {
			if own {
				l.h.guardAll(l.h.askBefore("quit"), func() {
					l.h.work.end()
					l.h.p.Quit()
				})
				return
			}
			l.h.set("App.sessionsStatus", l.h.trf("autodoc.crew.session_ending", w.Name))
			do(l.h, func(ctx context.Context) feature.AnswerOf[string] {
				return feature.Answered("", sessionhost.End(ctx, l.h.sessionDir, w.ID))
			}, func(a feature.AnswerOf[string]) {
				if a.Err() != nil {
					l.h.set("App.sessionsStatus", a.Err().Error())
					return
				}
				l.load()
			})
		},
	})
}

// nameSession has the status line say the session's name.
func (h *Host) nameSession(name string) {
	h.sessionName = name
	h.setWhere(h.where)
}

// learnSessionName has the status line say the name that this window's session has: the user's, when it was
// given one. told is the one this window gave it, which it has when the daemon doesn't know it yet.
func (h *Host) learnSessionName(told string) {
	id := h.work.ID()
	h.askSessionName(id, func(name string) {
		if id != h.work.ID() {
			return
		}
		if name == id {
			name = told
		}
		h.nameSession(name)
	})
}

// askSessionName tells then, on the loop, what session id is called, its id when that isn't known.
func (h *Host) askSessionName(id string, then func(name string)) {
	do(h, func(ctx context.Context) feature.AnswerOf[string] {
		v, err := h.session.Call(ctx, "session.history", id)
		var a struct{ Session store.WorkSession }
		if err == nil {
			err = readAnswer(v, &a)
		}
		return feature.Answered(a.Session.Name, err)
	}, func(a feature.AnswerOf[string]) {
		name := a.Value
		if a.Err() != nil || name == "" {
			name = id
		}
		then(name)
	})
}

// relaunched is what Run returns for a relaunch: into the session the user chose, or this window's own,
// which goes on meanwhile.
func (h *Host) relaunched() error {
	switch {
	case h.nextFrom.id != "":
		return RelaunchIn{From: h.nextFrom.id, Agents: h.nextFrom.agents, Folder: h.nextFolder}
	case h.nextSession != "":
		return RelaunchIn{Session: h.nextSession, Folder: h.nextFolder}
	case h.work != nil && !h.work.ends() && !errors.Is(h.work.gone(), sessionhost.ErrTaken):
		return RelaunchIn{Session: h.work.ID(), Folder: h.sessionFolder()}
	}
	return ErrRelaunch
}
