// Package start is the start page: the projects opened before, the last one first, or a folder typed.
// It opens by itself when the window has no project, and as Project › Open….
package start

import (
	"context"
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
		"App.projectPreviewTitle": "", "App.projectPreviewText": "", "App.projectPreviewAt": 0}
}

func (p *Page) Commands() map[string]feature.Command {
	return map[string]feature.Command{"App.openProject": feature.None(p.Open)}
}

func (p *Page) Catalog() []feature.Entry {
	return []feature.Entry{feature.Builtin("project.open", "open a project", "App.openProject()", p.Open)}
}

func (p *Page) Picks() map[string]feature.Picker {
	return map[string]feature.Picker{"project": picker{p.pick, p}}
}

// Started opens the page in a window with no project.
func (p *Page) Started() {
	if p.cur.Root() == "" {
		p.list(p.c.BeneathSession) // a session may be live, in a project
	}
}

// Open lists the projects opened before, and opens the page.
func (p *Page) Open() { p.list(func(open func()) { open() }) }

func (p *Page) list(how func(open func())) {
	p.c.Ticket(&p.typed, feature.TicketLocal)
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

// Accept opens the folder typed, when the text is a folder's whole path, and else the row chosen.
func (k picker) Accept(i int, text string) {
	tk := k.newer()
	dir := typed(text)
	if dir == "" {
		k.Pick.Accept(i, text)
		return
	}
	k.page.c.Go(func(context.Context) any { return isFolder(dir) }, func(v any) {
		switch {
		case !tk.Current(): // answered again since, or the page closed or opened again
		case v.(bool):
			k.page.c.Close(k.Dialog)
			k.page.open(dir)
		default:
			k.Pick.Accept(i, text)
		}
	})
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

// isFolder is whether a folder is at path. Off the loop: a disk may be slow to say.
func isFolder(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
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
