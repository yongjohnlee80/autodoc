package start

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yongjohnlee80/autodoc/internal/proctree"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// File › New project…: a name, the folder it goes in, and whether a git repository starts in it.

// fresh is the new project as it is written down in the dialog.
type fresh struct {
	name, place string
	git         bool
	seq         uint64 // its makings: only the latest is opened
}

// New opens the dialog: in the folder that the project open now is in, else the one used last, else the home folder.
func (p *Page) New() {
	p.c.Close(p.pick.Dialog)
	p.fresh.name, p.fresh.git = "", false
	if dir := p.beside(); dir != "" {
		p.fresh.place = dir
	} else if p.fresh.place == "" {
		p.fresh.place, _ = os.UserHomeDir()
	}
	feature.SetField(p.c, "App.projectNewName", "")
	feature.SetField(p.c, "App.projectNewPlace", p.fresh.place)
	p.c.Set("App.projectNewGit", false)
	p.says()
	p.c.Go(func(context.Context) any { _, err := exec.LookPath("git"); return err == nil }, func(v any) {
		p.c.Set("App.projectGitThere", v.(bool))
	})
	p.c.Open("projectNew")
}

func (p *Page) named(name string)   { p.fresh.name = strings.TrimSpace(name); p.says() }
func (p *Page) placed(place string) { p.fresh.place = place; p.says() }

// placeChosen is the folder that was looked for, for the project to go in.
func (p *Page) placeChosen(dir string) {
	p.c.Close("projectPlace")
	feature.SetField(p.c, "App.projectNewPlace", dir)
	p.placed(dir)
}

// says shows the folder that would be made. What was said of another holds no more.
func (p *Page) says() {
	p.c.Set("App.projectNewNote", "")
	text := ""
	if dir, _ := p.fresh.dir(); dir != "" {
		text = p.c.Trf("autocode.new.path", dir)
	}
	p.c.Set("App.projectNewPath", text)
}

// dir is the new project's folder, "" when what is written down makes none: then why, a text's id.
func (f fresh) dir() (dir, why string) {
	place := typed(f.place)
	switch {
	case f.name == "":
		return "", "autocode.new.no_name"
	case strings.ContainsAny(f.name, `/\`) || f.name == "." || f.name == "..":
		return "", "autocode.new.bad_name"
	case place == "":
		return "", "autocode.new.bad_place"
	}
	return filepath.Join(place, f.name), ""
}

// create makes the project written down, and opens it. What stands against it is said in the dialog, which stays.
func (p *Page) create() {
	refuse := func(text string) {
		p.c.Set("App.projectNewNote", text)
		p.c.Post(func() { p.c.Open("projectNew") }) // by its button it closes: the same turn can't open it again
	}
	dir, why := p.fresh.dir()
	if why != "" {
		refuse(p.c.Trf(why, p.fresh.name))
		return
	}
	p.make(dir, p.fresh.git, refuse)
}

// errThere is the error of a folder that is there already, with something in it.
var errThere = errors.New("the folder is there already")

// make makes the folder dir, with a git repository in it when git, and opens it. refuse is told why none is made; nil
// opens a folder that is there and has something in it as it is, and says another failure as any is said.
func (p *Page) make(dir string, git bool, refuse func(why string)) {
	tk := p.c.Ticket(&p.fresh.seq, feature.TicketLocal)
	type made struct{ err, git error }
	p.c.Go(func(ctx context.Context) any {
		if err := makeFolder(dir); err != nil && (refuse != nil || !errors.Is(err, errThere)) {
			return made{err: err}
		}
		if !git {
			return made{}
		}
		return made{git: gitInit(ctx, dir)}
	}, func(v any) {
		m := v.(made)
		switch {
		case errors.Is(m.err, errThere):
			refuse(p.c.Trf("autocode.new.there", dir))
			return
		case m.err != nil && refuse != nil:
			refuse(p.c.Trf("autocode.start.make_failed", dir) + ": " + feature.WireMessage(m.err))
			return
		case m.err != nil:
			p.c.Failed(p.c.Trf("autocode.start.make_failed", dir), m.err)
			return
		case m.git != nil: // the project is made all the same
			p.c.Failed(p.c.Trf("autocode.new.git_failed", dir), m.git)
		}
		if tk.Current() {
			p.c.Close("projectNew")
			p.c.Close(p.pick.Dialog)
			p.open(dir)
		}
	})
}

// makeFolder makes dir and the folders above it. One that is there and empty will do.
func makeFolder(dir string) error {
	es, err := os.ReadDir(dir)
	switch {
	case err == nil && len(es) > 0:
		return errThere
	case err == nil || !errors.Is(err, fs.ErrNotExist):
		return err
	}
	return os.MkdirAll(dir, 0o755)
}

// gitInit starts a git repository in dir, whatever repository this program was started from: one started in a hook of
// git's has variables that name that one, and git itself says which they are.
func gitInit(ctx context.Context, dir string) error {
	names, err := proctree.NoWindow(exec.CommandContext(ctx, "git", "rev-parse", "--local-env-vars")).Output()
	if err != nil {
		return fmt.Errorf("git rev-parse --local-env-vars: %w", err)
	}
	theirs := strings.Fields(string(names))
	cmd := proctree.NoWindow(exec.CommandContext(ctx, "git", "init", "--quiet"))
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(theirs, name)
	})
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
