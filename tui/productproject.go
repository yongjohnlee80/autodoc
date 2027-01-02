package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// ANOTHER PROGRAM'S PROJECT AND ITS KB. Such a program shows a folder, its project, which no
// workspace need hold, beside a KB: the workspace in use, entered and changed as in AutoDoc's own
// window. Which folder, and which KB was chosen for it, the program says (Product.Project,
// Product.KB), and it is told what the user chooses here. The host asks at each use and keeps no
// copy, since the program moves its project while the window runs (Core.ProjectMoved).

// project is the folder p's window shows now; "" for none, and for AutoDoc.
func (p *Product) project() string {
	if p == nil || p.Project == nil {
		return ""
	}
	return p.Project()
}

// hasProjects is whether p's windows are on a folder each.
func (p *Product) hasProjects() bool { return p != nil && p.Project != nil }

// productFiles is the window's QML and texts for the program called title: its name stands where AutoDoc's
// does (inItsName), and, with projects, the list of sessions is headed by project: a table's column has its
// title from the text alone, and no binding.
type productFiles struct {
	fs.FS
	title    string
	projects bool
	// made answers the files that the program makes itself, in place of AutoDoc's or beside them, by their names;
	// nil for none
	made func() map[string]string
}

const sessionsQML = "dialogs/Sessions.qml"

func (f productFiles) Open(name string) (fs.File, error) {
	var made map[string]string
	if f.made != nil {
		made = f.made()
	}
	if src, ok := made[name]; ok {
		return &readFile{Reader: bytes.NewReader([]byte(src)), info: madeInfo{path.Base(name), int64(len(src))}}, nil
	}
	file, err := f.FS.Open(name)
	if d, ok := file.(fs.ReadDirFile); ok && err == nil && slices.ContainsFunc(slices.Collect(maps.Keys(made)), func(m string) bool { return path.Dir(m) == name }) {
		return madeDir{d, name, made}, nil
	}
	texts := strings.HasPrefix(name, "i18n/") && strings.HasSuffix(name, ".xml")
	if err != nil || !texts && (!f.projects || name != sessionsQML) {
		return file, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	if texts {
		b = inItsName(b, f.title)
	} else {
		b = bytes.Replace(b, []byte(`"WORKSPACE"`), []byte(`"PROJECT"`), 1)
	}
	return &readFile{Reader: bytes.NewReader(b), info: info}, nil
}

// madeDir is a folder with the files that the program makes beside AutoDoc's. It is listed whole, whatever n is.
type madeDir struct {
	fs.ReadDirFile
	name string
	made map[string]string
}

func (d madeDir) ReadDir(int) ([]fs.DirEntry, error) {
	out, err := d.ReadDirFile.ReadDir(-1)
	for file, src := range d.made {
		base := path.Base(file)
		if err == nil && path.Dir(file) == d.name && !slices.ContainsFunc(out, func(e fs.DirEntry) bool { return e.Name() == base }) {
			out = append(out, fs.FileInfoToDirEntry(madeInfo{base, int64(len(src))}))
		}
	}
	slices.SortFunc(out, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return out, err
}

// madeInfo is a made file's.
type madeInfo struct {
	name string
	size int64
}

func (i madeInfo) Name() string     { return i.name }
func (i madeInfo) Size() int64      { return i.size }
func (madeInfo) Mode() fs.FileMode  { return 0o444 }
func (madeInfo) ModTime() time.Time { return time.Time{} }
func (madeInfo) IsDir() bool        { return false }
func (madeInfo) Sys() any           { return nil }

var (
	catalogMessage = regexp.MustCompile(`(?s)<message id="([^"]+)">.*?</message>`)
	autodocsName   = regexp.MustCompile(`AutoDoc(이|가|은|는|을|를|과|와)?`)
)

// aboutAutodoc are the texts that mean AutoDoc itself whoever shows them, by the beginning of their ids.
var aboutAutodoc = []string{"autodoc.text.product.", "autodoc.notice.product.", "autodoc.dialog.mismatch.", "autodoc.text.settings.root_overlaps_autodoc_dirs",
	"autodoc.text.update.", "autodoc.notice.update.", "autodoc.notice.startup."}

// inItsName is a catalog of AutoDoc's with title where its texts name AutoDoc as the program the user is in. A
// Korean particle goes by the sound a name ends in, which isn't known of title: both forms are given, as the
// texts do for the names they are filled with.
func inItsName(catalog []byte, title string) []byte {
	both := map[string]string{"이": "이(가)", "가": "이(가)", "은": "은(는)", "는": "은(는)", "을": "을(를)", "를": "을(를)", "과": "과(와)", "와": "과(와)"}
	return catalogMessage.ReplaceAllFunc(catalog, func(m []byte) []byte {
		id := string(catalogMessage.FindSubmatch(m)[1])
		if slices.ContainsFunc(aboutAutodoc, func(p string) bool { return strings.HasPrefix(id, p) }) {
			return m
		}
		return autodocsName.ReplaceAllFunc(m, func(n []byte) []byte {
			return []byte(title + both[strings.TrimPrefix(string(n), "AutoDoc")])
		})
	})
}

// readFile is a file whose bytes were read already.
type readFile struct {
	*bytes.Reader
	info fs.FileInfo
}

func (f *readFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (*readFile) Close() error                 { return nil }

// inProject is whether abs, a path on this machine, is in the project's folder.
func (h *Host) inProject(abs string) bool {
	root := h.product.project()
	if root == "" || abs == "" {
		return false
	}
	rel, err := filepath.Rel(root, abs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// pathShown is abs, a path on this machine, as the user reads it: in the project's folder by its path there.
func (h *Host) pathShown(abs string) string {
	if !h.inProject(abs) {
		return abs
	}
	rel, err := filepath.Rel(h.product.project(), abs)
	if err != nil || rel == "." {
		return abs
	}
	return rel
}

// folder is where a relative path, a new terminal and a file dialog start: the project's folder for
// another program, "" with none open; the folder of the workspace in use for AutoDoc.
func (h *Host) folder() string {
	if h.product != nil {
		return h.product.project()
	}
	return h.rootOf(h.ws)
}

// showWhere puts the place on the status line in state, "" while connected.
func (h *Host) showWhere(state string) {
	h.whereState = state
	if state == "" {
		h.setWhere(h.whereNow())
		return
	}
	h.setWhere(h.whereAs(state))
}

// whereNow is the status line's place while connected: AutoDoc's version and the workspace in use,
// or another program's project and the KB in use.
func (h *Host) whereNow() string {
	if h.product == nil {
		return fmt.Sprintf("autodoc %s · %s", h.session.Version(), h.ws)
	}
	return h.whereAs("")
}

// whereAs is the status line's place in state, "" while connected. Another program's names its
// project and its KB whatever the state.
func (h *Host) whereAs(state string) string {
	if h.product == nil {
		return "autodoc [" + state + "]"
	}
	project, kb := h.tr("autodoc.text.product.no_project"), h.ws
	if root := h.product.project(); root != "" {
		project = filepath.Base(root)
	}
	if kb == "" {
		kb = h.tr("autodoc.text.product.no_kb")
	}
	where := project + " · " + kb
	if state != "" {
		where += " [" + state + "]"
	}
	return where
}

// saidKB is a KB in use that was not the project's choice, as it was last said.
type saidKB struct{ project, chosen, ws string }

// sayKB says once, by name, that the KB in use is not the one chosen for the project in the window,
// and how to change it. It compares with the program's own record, never with what the window was
// started with: the KB used last is a fallback too.
func (h *Host) sayKB() {
	if h.product == nil || h.product.KB == nil || h.ws == "" {
		return
	}
	now := saidKB{project: h.product.project(), chosen: h.product.KB(), ws: h.ws}
	if now.chosen == now.ws {
		h.kbSaid = saidKB{}
		return
	}
	if now == h.kbSaid {
		return
	}
	h.kbSaid = now
	if now.chosen == "" {
		h.notify(h.trf("autodoc.notice.product.the_kb_in_use_none_chosen", now.ws))
		return
	}
	h.notify(h.trf("autodoc.notice.product.the_kb_in_use_is_not_the_one_chosen", now.ws, now.chosen))
}

// kbChosen tells the program that the user picked name in the picker. The switch stands whatever it
// answers; a record it could not write is said, and picking the row again tries again.
func (h *Host) kbChosen(name string) {
	if h.product == nil || h.product.KBChosen == nil {
		return
	}
	h.kbSaid = saidKB{} // a choice is no fallback
	if err := h.product.KBChosen(name); err != nil {
		h.failed(h.trf("autodoc.notice.product.the_choice_of_kb_was_not_saved", name), err)
	}
}

// kbRenamed tells the program that the KB in use has another name, given here or by another client.
func (h *Host) kbRenamed(from, to string) {
	if h.product == nil || h.product.KBRenamed == nil || from == to {
		return
	}
	if err := h.product.KBRenamed(from, to); err != nil {
		h.failed(h.trf("autodoc.notice.product.the_choice_of_kb_was_not_saved", to), err)
	}
}

// ProjectSession leaves this window's session for folder's (docs/decisions/sessions.md#another-programs-sessions).
func (c core) ProjectSession(folder string, still func() bool, here func()) {
	h := c.h
	if h.work == nil {
		here()
		return
	}
	c.Go(func(ctx context.Context) any { return sessionhost.LiveIn(ctx, h.work.stateDir, folder) }, func(v any) {
		if !still() {
			return
		}
		id, _ := v.(string)
		if h.ownSession(id) || id == "" && h.sessionFolder() == "" {
			here()
			return
		}
		if id == "" {
			id = FreshSession
		}
		h.sessionList.leave(id, sessionFrom{}, folder, still)
	})
}

// BeforeNewProject asks over unsaved changes before a new project is made, when its session will be another
// one: no session is live in a folder that isn't there yet, so a window whose session has a project leaves it.
func (c core) BeforeNewProject(then func()) {
	h := c.h
	if h.work == nil || h.sessionFolder() == "" {
		then() // the window goes on, and its files with it
		return
	}
	h.guardAll(h.askBefore("quit"), then)
}

// BeneathSession puts the question away while open runs: closed from under another dialog, it would take that
// one with it.
func (c core) BeneathSession(open func()) {
	l := c.h.sessionList
	asked := l.start
	if asked {
		l.layered++
		c.h.closeDialog("sessions")
	}
	open()
	if asked {
		c.h.open("sessions")
	}
}

// ProjectMoved is another program's project having changed: Product.Project answers the new one. What
// was asked for the one before (feature.TicketProject) is stale from here, and the status line and
// the page's title follow. The KB is the program's to settle next, on the same turn of the loop
// (UseWorkspace); once it has, one that is not the project's choice is said.
func (c core) ProjectMoved() {
	h := c.h
	h.projectGen++
	h.showWhere(h.whereState) // connected or not, as it is now
	h.showTitle()
	h.setDirty(h.file.dirty) // the status line's middle: a file is of this project, or of none, by the folder
	h.p.Post(h.sayKB)
	h.tellSession()
}

// errWorkspaceNotReady is a workspace that cannot be entered: not listed, or not served.
var errWorkspaceNotReady = errors.New("that workspace is not ready")

// UseWorkspace enters the workspace name, when it is listed and ready: nothing when it is the one in
// use, an error and no change when it is not.
func (c core) UseWorkspace(name string) error {
	h := c.h
	if name == h.ws && h.entered {
		return nil
	}
	for _, w := range h.workspaces.All() {
		if w.name == name && w.state == "ready" {
			h.enter(name)
			return nil
		}
	}
	return fmt.Errorf("%s: %w", name, errWorkspaceNotReady)
}

// ticketMoved is whether the project has moved since generation gen, for a ticket of that scope.
func (h *Host) ticketMoved(scope feature.TicketScope, gen uint64) bool {
	return scope == feature.TicketProject && h.projectGen != gen
}
