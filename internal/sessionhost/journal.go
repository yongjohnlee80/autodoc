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

// line is one of the journal's file: how the session is from there on, or something that happened.
type line struct {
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
	told    bool // a window said its facts: before that there is nothing to call the session by
	changed bool // rec isn't reported as it is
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
			_, err = f.Write(append(b, '\n'))
			err = errors.Join(err, f.Close())
		}
	}
	j.broken = err != nil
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
	j.mu.Unlock()
	j.wake()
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
	first, was := !j.told, j.rec.Facts
	if !first {
		f.Name = was.Name
	}
	if f.Name == "" {
		f.Name = j.rec.ID
	}
	j.rec.Facts = f
	moved := !first && (was.WorkspaceUID != f.WorkspaceUID || was.Workspace != f.Workspace || was.Folder != f.Folder)
	if first || moved {
		j.told, j.changed = true, true
		rec := j.rec
		j.write(line{Session: &rec})
	}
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

// ReportLeft reports what the processes of sessions that are gone had not, and removes each file whose
// events the daemon has. A session whose process answers is left alone.
func ReportLeft(ctx context.Context, stateDir string, call func(ctx context.Context, verb string, params ...any) (any, error)) error {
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
		if !j.told { // no window ever said what it was: nobody can miss it
			j.drop()
			continue
		}
		if !j.report(ctx, call) {
			all = errors.Join(all, errors.New("session "+id+": its history is not reported"))
			continue
		}
		j.drop()
	}
	return all
}

// readJournal is a file's journal, all of it to be reported. A line cut short, by a crash as it was
// written, ends it.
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
			break
		}
		switch {
		case l.Session != nil:
			j.rec, j.changed = *l.Session, true
			j.told = j.rec.Name != ""
		case l.Event != nil:
			j.waits = append(j.waits, *l.Event)
			j.last = l.Event.No
		}
	}
	return j, nil
}
