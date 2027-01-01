package sessionhost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
)

// ReportsSince is the daemon's first protocol that keeps sessions (docs/decisions/sessions.md#what-is-kept-of-a-session).
const ReportsSince = 60

// reportMost is how many events one report carries at most: the daemon's own bound.
const reportMost = 500

// Facts are what a window knows of its session and the session's process doesn't: where it is now, and
// the name it is made with. The first name told is the session's; later it is the user's to change.
type Facts struct {
	Name         string `json:"name"`
	WorkspaceUID string `json:"workspace_uid"`
	Workspace    string `json:"workspace"`
	Folder       string `json:"folder"`
	// Used is that the session is worth a place in the list though nothing has run in it: a file is open,
	// or the user named it.
	Used bool `json:"used,omitempty"`
}

// record is a session as it is reported.
type record struct {
	ID      string `json:"id"`
	Product string `json:"product"`
	Scope   string `json:"scope"`
	Proc    string `json:"proc"`
	Created int64  `json:"created"`
	Facts
}

type event struct {
	No     int64  `json:"no"`
	At     int64  `json:"at"`
	What   string `json:"what"`
	Who    string `json:"who,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// line is one of the journal's file: how the session is from there on, something that happened, or the
// store that all of it belongs to.
type line struct {
	Store   string  `json:"store,omitempty"`
	Session *record `json:"session,omitempty"`
	Event   *event  `json:"event,omitempty"`
}

// journal is what happened in a session, until the daemon has it. Each event is in the file before it
// is sent, so that none is lost with the process: the next window reports what is left (ReportLeft).
type journal struct {
	path string // "" keeps no file
	wake func()

	mu      sync.Mutex
	rec     record
	store   string // the store whose daemon is told, "" while none was: no other is
	named   bool   // a window said its facts: before that there is nothing to call the session by
	used    bool   // something ran in it, or a window said that it is used
	told    bool   // both: only then is the daemon told of it, so an empty one leaves nothing in the list
	changed bool   // rec isn't reported as it is
	last    int64
	waits   []event
	broken  bool // the file can't be written: what happens is still sent
}

func newJournal(path string, rec record) *journal {
	j := &journal{path: path, rec: rec, wake: func() {}}
	j.write(line{Session: &rec})
	return j
}

func (j *journal) write(l line) {
	if j.path == "" || j.broken {
		return
	}
	b, err := json.Marshal(l)
	if err == nil {
		var f *os.File
		if f, err = os.OpenFile(j.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, err = f.Write(append(append([]byte{'\n'}, b...), '\n')) // on a line of its own, after one that was cut short
			err = errors.Join(err, f.Close())
		}
	}
	j.broken = err != nil
}

// belongs says that the journal is store's, the first one said, and reports whether it is. It is in the
// file before anything is sent, so that whoever finds the file sends it to no other store. When it can't
// be written there, there is no file any more: what happens is still sent by this process.
func (j *journal) belongs(store string) bool {
	if j == nil || store == "" {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.store == "" {
		j.store = store
		if j.write(line{Store: store}); j.broken && j.path != "" {
			_ = os.Remove(j.path)
		}
	}
	return j.store == store
}

// add keeps that something happened now.
func (j *journal) add(what, who, detail string) {
	if j == nil {
		return
	}
	j.mu.Lock()
	j.last++
	e := event{No: j.last, At: time.Now().UnixNano(), What: what, Who: text(who, 500), Detail: text(detail, 500)}
	j.waits = append(j.waits, e)
	j.write(line{Event: &e})
	if strings.HasSuffix(what, "_started") {
		j.used = true
		j.settle()
	}
	j.mu.Unlock()
	j.wake()
}

// scoped is that the session has its crew's scope now.
func (j *journal) scoped(scope string) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if scope == "" || scope == j.rec.Scope {
		return
	}
	j.rec.Scope = scope
	if j.told {
		j.changed = true
		rec := j.rec
		j.write(line{Session: &rec})
	}
}

// settle has the daemon told from now on, once the session is named and used. The lock is held.
func (j *journal) settle() {
	if j.told || !j.named || !j.used {
		return
	}
	j.told, j.changed = true, true
	rec := j.rec
	j.write(line{Session: &rec})
}

// empty is that the daemon was never to be told of the session: nobody can miss it.
func (j *journal) empty() bool {
	if j == nil {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return !j.told
}

// text is s as the daemon keeps one.
func text(s string, most int) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "?")
	for len(s) > most {
		s = strings.ToValidUTF8(s[:most], "")
	}
	return s
}

// tell takes a window's facts.
func (j *journal) tell(f Facts) {
	if j == nil {
		return
	}
	f.Name, f.Workspace, f.WorkspaceUID, f.Folder = text(f.Name, 500), text(f.Workspace, 500), text(f.WorkspaceUID, 500), text(f.Folder, 4000)
	j.mu.Lock()
	first, was, used := !j.named, j.rec.Facts, f.Used
	f.Used = false // it is of the journal, not of what is kept
	if !first {
		f.Name = was.Name
	}
	if f.Name == "" {
		f.Name = j.rec.ID
	}
	j.rec.Facts = f
	moved := !first && (was.WorkspaceUID != f.WorkspaceUID || was.Workspace != f.Workspace || was.Folder != f.Folder)
	j.named, j.used = true, j.used || used
	if j.told && moved {
		j.changed = true
		rec := j.rec
		j.write(line{Session: &rec})
	}
	j.settle()
	j.mu.Unlock()
	if moved {
		j.add("workspace_changed", "", f.Workspace)
		return
	}
	j.wake()
}

// report sends what waits, by call, until all is sent or one fails; it reports whether all is.
func (j *journal) report(ctx context.Context, call func(ctx context.Context, verb string, params ...any) (any, error)) bool {
	if j == nil {
		return true
	}
	for {
		j.mu.Lock()
		if !j.told || !j.changed && len(j.waits) == 0 {
			done := j.told
			j.mu.Unlock()
			return done
		}
		rec, events := j.rec, append([]event(nil), j.waits[:min(len(j.waits), reportMost)]...)
		j.mu.Unlock()
		last, err := send(ctx, call, rec, events)
		if err != nil {
			return false
		}
		if n := len(events); n > 0 && last < events[n-1].No { // it has fewer than were sent: another store's daemon, say
			return false
		}
		j.mu.Lock()
		j.changed = j.rec != rec
		for len(j.waits) > 0 && j.waits[0].No <= last {
			j.waits = j.waits[1:]
		}
		j.mu.Unlock()
	}
}

func send(ctx context.Context, call func(context.Context, string, ...any) (any, error), rec record, events []event) (int64, error) {
	v, err := call(ctx, "session.report", wire(rec), wire(events))
	if err != nil {
		return 0, err
	}
	m, _ := v.(map[string]any)
	last, ok := m["last"].(int64)
	if !ok {
		return 0, errors.New("the daemon's answer names no event")
	}
	return last, nil
}

// wire is v as a call's param: maps and lists, whole numbers int64.
func wire(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var out any
	if d.Decode(&out) != nil || out == nil {
		return []any{}
	}
	return whole(out)
}

// drop removes the file: the daemon has all of it, and nothing more will happen.
func (j *journal) drop() {
	if j != nil && j.path != "" {
		_ = os.Remove(j.path)
	}
}

func journalPath(stateDir, id string) string { return filepath.Join(Folder(stateDir), id+".events") }

// Reporter is a connection to a daemon whose calls can be held to one store's, however often it is made
// anew meanwhile (internal/client's Session).
type Reporter interface {
	StoreID() string
	Protocol() int64
	CallStore(ctx context.Context, store, verb string, params ...any) (any, error)
}

// ReportLeft reports what the processes of sessions that are gone had not, and removes each file whose
// events the daemon has. A session whose process answers or lives is left alone, and so is one that belongs to
// another store than d's: it waits for its own. One whose process never met a daemon belongs to the
// first.
func ReportLeft(ctx context.Context, stateDir string, d Reporter) error {
	clearLogs(ctx, stateDir)
	store := d.StoreID()
	if d.Protocol() < ReportsSince || store == "" {
		return nil
	}
	call := func(ctx context.Context, verb string, params ...any) (any, error) {
		return d.CallStore(ctx, store, verb, params...)
	}
	files, err := filepath.Glob(filepath.Join(Folder(stateDir), "*.events"))
	if err != nil {
		return err
	}
	var all error
	for _, path := range files {
		id := strings.TrimSuffix(filepath.Base(path), ".events")
		if CheckID(id) != nil {
			continue
		}
		if c, err := ipc.Dial(ctx, address(stateDir, id)); err == nil {
			_ = c.Close()
			continue
		}
		j, err := readJournal(path)
		if err != nil {
			all = errors.Join(all, err)
			continue
		}
		if j.rec.Proc != "" && !crew.ProcGone(j.rec.Proc) { // it ends just now: it listens no more, and writes still
			continue
		}
		if !j.told { // no window ever said what it was: nobody can miss it
			j.drop()
			continue
		}
		if j.store != "" && j.store != store {
			continue
		}
		if j.store == "" {
			if j.broken = false; !j.belongs(store) || j.broken {
				all = errors.Join(all, errors.New("session "+id+": its history can't be bound to a store"))
				continue
			}
		}
		if !j.report(ctx, call) {
			all = errors.Join(all, errors.New("session "+id+": its history is not reported"))
			continue
		}
		j.drop()
	}
	return all
}

// clearLogs removes the empty logs of sessions that are gone. A process removes its own at its end, but
// where a file in use can't be removed it stays. One just made may be of a process that is starting.
func clearLogs(ctx context.Context, stateDir string) {
	files, _ := filepath.Glob(logPath(stateDir, "*"))
	for _, path := range files {
		id := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if s, err := os.Stat(path); err == nil && s.Size() == 0 && time.Since(s.ModTime()) > time.Minute && CheckID(id) == nil && !Runs(ctx, stateDir, id) {
			_ = os.Remove(path)
		}
	}
}

// readJournal is a file's journal, all of it to be reported. A line cut short, by a crash as it was
// written, is passed over; only the store's can follow it.
func readJournal(path string) (*journal, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	j := &journal{path: path, wake: func() {}, broken: true} // it is read, never added to
	in := bufio.NewScanner(f)
	in.Buffer(nil, 1<<20)
	for in.Scan() {
		var l line
		if json.Unmarshal(in.Bytes(), &l) != nil {
			continue
		}
		switch {
		case l.Store != "":
			j.store = l.Store
		case l.Session != nil:
			j.rec, j.changed = *l.Session, true
			j.told = j.rec.Name != "" // written once it was named and used
		case l.Event != nil:
			j.waits = append(j.waits, *l.Event)
			j.last = l.Event.No
		}
	}
	return j, nil
}

// LiveIn is the session in folder whose process answers, the last used of several, "" for none. It is read
// from the sessions' own files, so no daemon is asked. One that is empty, which nobody can miss, is not found.
func LiveIn(ctx context.Context, stateDir, folder string) string {
	files, _ := filepath.Glob(journalPath(stateDir, "*"))
	id, last := "", int64(0)
	for _, path := range files {
		j, err := readJournal(path)
		if err != nil || !j.told || j.rec.Folder != folder || len(j.waits) == 0 {
			continue
		}
		// each event is in the file for as long as the session lives
		if at := j.waits[len(j.waits)-1].At; at > last && Runs(ctx, stateDir, j.rec.ID) {
			id, last = j.rec.ID, at
		}
	}
	return id
}
