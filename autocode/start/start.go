// Package start is the way into a project: the start page, with the projects opened before, the last one first, a
// folder typed or looked for, and one made when it isn't there; and the dialog for a new project (new.go). The page
// opens by itself when the window has no project, and as File › Open project….
package start

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/yongjohnlee80/autodoc/autocode/project"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
)

// Page is the start page, a feature.
type Page struct {
	c       feature.Core
	records *project.Records
	cur     *project.Current
	pick    *feature.Pick[project.Project]
	gone    string // the folder that the window's session was in, and that is gone
	typed   uint64 // the typed folders looked at: only the latest is opened
	fresh   fresh  // the new project being written down (new.go)
	shown   bool   // the page opened by itself
}

// New is the start page over records, which moves cur. gone is the folder that the window's session was in,
// when it is there no more: the page says so.
func New(c feature.Core, records *project.Records, cur *project.Current, gone string) *Page {
	p := &Page{c: c, records: records, cur: cur, gone: gone}
	rows := feature.NewRows(tuidecl.NewListModel("key", "name", "folder"), func(_ int, x project.Project) feature.RowOf {
		return feature.RowOf{"key": x.Root, "name": filepath.Base(x.Root), "folder": x.Root}
	})
	p.pick = &feature.Pick[project.Project]{Core: c, Dialog: "projectPick", Name: "project", List: rows, Field: "App.projectField",
		Match: func(x project.Project) string { return x.Root }, Preview: preview,
		Scope: feature.TicketLocal, Choose: func(x project.Project) { p.open(x.Root) }}
	return p
}

func (*Page) Name() string { return "start" }

func (p *Page) State() map[string]any {
	return map[string]any{"App.projectRows": p.pick.List.Model(), "App.projectField": "", "App.projectTitle": "",
		"App.projectPreviewTitle": "", "App.projectPreviewText": "", "App.projectPreviewAt": 0,
		"App.projectNote": "", "App.projectFolder": "",
		"App.projectNewName": "", "App.projectNewPlace": "", "App.projectNewPath": "", "App.projectNewNote": "",
		"App.projectNewGit": false, "App.projectGitThere": false}
}

func (p *Page) Commands() map[string]feature.Command {
	return map[string]feature.Command{
		"App.openProject":         feature.None(p.Open),
		"App.browseProject":       feature.None(func() { p.browse("projectFolder", p.beside()) }),
		"App.projectFolderChosen": feature.OneString("a folder", p.chosen),
		"App.newProject":          feature.None(p.New),
		"App.projectNewNamed":     feature.OneString("a name", p.named),
		"App.projectNewPlaced":    feature.OneString("a folder", p.placed),
		"App.toggleProjectNewGit": feature.None(func() { p.fresh.git = !p.fresh.git; p.c.Set("App.projectNewGit", p.fresh.git) }),
		"App.browseProjectPlace":  feature.None(func() { p.browse("projectPlace", typed(p.fresh.place)) }),
		"App.projectPlaceChosen":  feature.OneString("a folder", p.placeChosen),
		"App.createProject":       feature.None(p.create),
	}
}

func (p *Page) Catalog() []feature.Entry {
	return []feature.Entry{feature.Builtin("project.open", "open a project", "App.openProject()", p.Open),
		feature.Builtin("project.new", "a new project", "App.newProject()", p.New)}
}

// Keys are on SPC's card, under a heading of their own: AGENTS, which a program without agents has no keys under, and
// which AutoCode's catalogs call PROJECT. The card has room for it there on the smallest screen, and nowhere else.
func (*Page) Keys() []feature.Key {
	return []feature.Key{
		{Card: feature.Leader, Seq: "Shift+P", Show: "P", Does: "open a project", Run: "App.openProject()", Group: feature.GroupAgents},
		{Card: feature.Leader, Seq: "Shift+N", Show: "N", Does: "a new project", Run: "App.newProject()", Group: feature.GroupAgents},
	}
}

// Cards are none of its own.
func (*Page) Cards() []feature.Card { return nil }

func (p *Page) Picks() map[string]feature.Picker {
	return map[string]feature.Picker{"project": picker{p.pick, p}}
}

// Started opens the page in a window with no project.
func (p *Page) Started() { p.byItself() }

// Unconnected opens it where no AutoDoc answers: a project is a folder, and is opened and edited without one.
// A connection that comes later doesn't open it again.
func (p *Page) Unconnected() { p.byItself() }

func (p *Page) byItself() {
	if p.cur.Root() == "" && !p.shown {
		p.shown = true
		p.list(p.c.BeneathSession) // a session may be live, in a project
	}
}

// Open lists the projects opened before, and opens the page.
func (p *Page) Open() { p.list(func(open func()) { open() }) }

func (p *Page) list(how func(open func())) {
	p.c.Ticket(&p.typed, feature.TicketLocal)
	p.c.Set("App.projectNote", "")
	title := p.c.Tr("autocode.start.title")
	if p.gone != "" && p.cur.Root() == "" {
		title = p.c.Trf("autocode.start.gone", lastOf(p.gone, 50))
	}
	p.c.Set("App.projectTitle", title)
	p.c.Go(func(context.Context) any {
		ps, err := p.records.Recent()
		return feature.Answered(ps, err)
	}, func(v any) {
		a := v.(feature.AnswerOf[[]project.Project])
		if a.Err() != nil {
			p.c.Failed(p.c.Tr("autocode.start.title"), a.Err()) // a folder can still be typed
		}
		p.pick.SetAll(a.Value)
		how(p.pick.Open)
	})
}

// lastOf is path, or its end when it is longer than most characters: a title that is cut loses what it says.
func lastOf(path string, most int) string {
	if r := []rune(path); len(r) > most {
		return "…" + string(r[len(r)-most+1:])
	}
	return path
}

// open moves the window to the project at dir.
func (p *Page) open(dir string) {
	p.cur.Switch(dir, func(err error) {
		if err != nil {
			p.c.Failed(p.c.Trf("autocode.start.opening", dir), err)
		}
	})
}

// preview is what is in a project's folder; its error is that the folder is gone.
func preview(x project.Project) func(context.Context) feature.AnswerOf[feature.Pane] {
	return func(context.Context) feature.AnswerOf[feature.Pane] {
		es, err := os.ReadDir(x.Root)
		if err != nil {
			return feature.Answered(feature.Pane{Title: x.Root}, err)
		}
		var b strings.Builder
		for i, e := range es {
			if i == 200 {
				b.WriteString("…\n")
				break
			}
			b.WriteString(e.Name())
			if e.IsDir() {
				b.WriteByte('/')
			}
			b.WriteByte('\n')
		}
		return feature.Answered(feature.Pane{Title: x.Root, Text: b.String()}, nil)
	}
}

// picker is the page's pick, whose field takes a folder's path as well as a filter.
type picker struct {
	*feature.Pick[project.Project]
	page *Page
}

// Filter shows the projects that match; what was said of the text before holds no more.
func (k picker) Filter(text string) {
	k.page.c.Set("App.projectNote", "")
	k.Pick.Filter(text)
}

// Accept opens the folder typed, when the text is a folder's whole path, and else the row chosen. A folder that
// isn't there is made, asked first. A text that is neither is said to be none.
func (k picker) Accept(i int, text string) {
	p, tk := k.page, k.newer()
	dir := typed(text)
	if dir == "" {
		if _, ok := k.Pick.List.At(i); !ok {
			note := p.c.Tr("autocode.start.empty")
			if word := strings.TrimSpace(text); word != "" {
				note = p.c.Trf("autocode.start.not_found", word)
			}
			p.c.Set("App.projectNote", note)
			return
		}
		k.Pick.Accept(i, text)
		return
	}
	p.c.Go(func(context.Context) any { return lookAt(dir) }, func(v any) {
		a := v.(at)
		switch {
		case !tk.Current(): // answered again since, or the page closed or opened again
		case a.folder:
			p.c.Close(k.Dialog)
			p.open(dir)
		case a.there:
			p.c.Set("App.projectNote", p.c.Trf("autocode.start.a_file", dir))
		case a.err != nil:
			p.c.Failed(dir, a.err)
		default:
			p.askToMake(dir)
		}
	})
}

// askToMake makes the folder dir and opens it, when the user wants that.
func (p *Page) askToMake(dir string) {
	p.c.Ask(feature.Question{Title: p.c.Tr("autocode.start.make_title"), Text: p.c.Trf("autocode.start.make_text", dir),
		Yes: p.c.Tr("autocode.start.make_yes"), OnYes: func() { p.make(dir, false, nil) }})
}

// browse opens one of the two folder dialogs, at the folder dir; "" is the home folder.
func (p *Page) browse(dialog, dir string) {
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	p.c.Set("App.projectFolder", dir)
	p.c.Open(dialog)
}

// beside is the folder that the window's project is in, "" with none: where the next one likely is.
func (p *Page) beside() string {
	if r := p.cur.Root(); r != "" {
		return filepath.Dir(r)
	}
	return ""
}

// chosen opens the folder that was looked for.
func (p *Page) chosen(dir string) {
	p.c.Ticket(&p.typed, feature.TicketLocal) // a folder typed before, still looked at, isn't opened over it
	p.c.Close("projectFolder")
	p.c.Close(p.pick.Dialog)
	p.open(dir)
}

// Dismiss is the page closed with nothing chosen: a folder still being looked at is not opened.
func (k picker) Dismiss() {
	k.newer()
	k.Pick.Dismiss()
}

// EnterRow opens the row's project.
func (k picker) EnterRow(i int) {
	k.newer()
	k.Pick.EnterRow(i)
}

// newer begins an answer to the page, whatever it is: a folder typed before it and still being looked
// at is not opened over it.
func (k picker) newer() feature.Ticket { return k.page.c.Ticket(&k.page.typed, feature.TicketLocal) }

// at is what is at a path: nothing, a folder, or something else.
type at struct {
	there, folder bool
	err           error // why it can't be said
}

// lookAt is what is at path. Off the loop: a disk may be slow to say.
func lookAt(path string) at {
	fi, err := os.Stat(path)
	switch {
	case err == nil:
		return at{there: true, folder: fi.IsDir()}
	case errors.Is(err, fs.ErrNotExist):
		return at{}
	}
	return at{err: err}
}

// typed is text as a whole path, ~ being the home folder; "" when it is none.
func typed(text string) string {
	dir := strings.TrimSpace(text)
	if rest, ok := strings.CutPrefix(dir, "~"); ok && (rest == "" || os.IsPathSeparator(rest[0])) {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = home + rest
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	return dir
}
