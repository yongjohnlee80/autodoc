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
//
// Unsaved text is asked about before anything is made, as the window may start again for the new project: a user who
// stays is left no empty folder. What stands against the folder comes before that question, so that nobody discards
// text for a project that can't be.
func (p *Page) make(dir string, git bool, refuse func(why string)) {
	tk := p.c.Ticket(&p.fresh.seq, feature.TicketLocal)
	p.c.Go(func(context.Context) any { return feature.Answered(dir, cantBeMade(dir)) }, func(v any) {
		switch err := v.(feature.AnswerOf[string]).Err(); {
		case !tk.Current(): // another is being made since
		case err != nil && (refuse != nil || !errors.Is(err, errThere)):
			p.notMade(dir, err, refuse)
		default:
			p.c.BeforeNewProject(func() {
				if tk.Current() {
					p.making(tk, dir, git, refuse)
				}
			})
		}
	})
}

// notMade says why there is no folder dir: to refuse, or with none as any failure is said.
func (p *Page) notMade(dir string, err error, refuse func(why string)) {
	switch failed := p.c.Trf("autocode.start.make_failed", dir); {
	case refuse == nil:
		p.c.Failed(failed, err)
	case errors.Is(err, errThere):
		refuse(p.c.Trf("autocode.new.there", dir))
	default:
		refuse(failed + ": " + feature.WireMessage(err))
	}
}

// making is make, asked about and nothing in the way.
func (p *Page) making(tk feature.Ticket, dir string, git bool, refuse func(why string)) {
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
		case m.err != nil:
			p.notMade(dir, m.err, refuse)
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
	if err := inTheWay(dir); err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o755)
}

// inTheWay is why no project can be made at dir: errThere for a folder with something in it. nil for one that is
// empty or isn't there.
func inTheWay(dir string) error {
	es, err := os.ReadDir(dir)
	switch {
	case err == nil && len(es) > 0:
		return errThere
	case errors.Is(err, fs.ErrNotExist):
		return nil
	}
	return err
}

// cantBeMade is inTheWay, and the error of a folder that isn't there and can't be made: one is made and taken away
// again in the nearest folder that is there, as no system says beforehand who may write where.
func cantBeMade(dir string) error {
	if err := inTheWay(dir); err != nil {
		return err
	}
	at := dir
	for _, err := os.Stat(at); errors.Is(err, fs.ErrNotExist) && filepath.Dir(at) != at; _, err = os.Stat(at) {
		at = filepath.Dir(at)
	}
	if at == dir { // there, and empty
		return nil
	}
	tried, err := os.MkdirTemp(at, ".autocode-")
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err // its path is the tried one's
		}
		return &fs.PathError{Op: "mkdir", Path: dir, Err: err}
	}
	return os.Remove(tried)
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
