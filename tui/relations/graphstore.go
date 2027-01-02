package relations

import (
	"context"
	"image/color"
	"math/rand/v2"
	"os"
	"slices"
	"time"

	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE VIEWS' GRAPH FILES — one graphStore for a window's GlobeMap and Mindmap, or for a terminal's
// Mindmap in cells (mindmap_cells.go): each workspace's graph file (graphconf.go) read once through
// the daemon (its root is on the daemon's disk), the user's beside the config; a view's groups
// initialised the first time it asks for them and the file written; the views' settings writing
// their edits. All on the loop: its reads and writes run off it, and hand back on it.

type GraphStore struct {
	c        feature.Core
	files    AbsoluteFiles       // the daemon's files by path (core's)
	userFile string              // graph.toml beside the config; "" for none
	byWS     map[wsRoot]*graphWS // by name and root: one removed and added again elsewhere has another file
	rnd      *rand.Rand
}

// wsRoot is a workspace as the store keeps it: its name and its root, so a name taken again by a
// workspace with another root (removed, then added again elsewhere) never reads or writes the file
// of the root it had before.
type wsRoot struct{ name, root string }

// wsRootNow is the workspace ws as last listed; its root "" while it is not. The views and their
// editors know whose groups they hold by it, never by the name alone.
func wsRootNow(c feature.Core, ws string) wsRoot {
	list := c.Workspaces()
	if i := slices.IndexFunc(list, func(w feature.Workspace) bool { return w.Name == ws }); i >= 0 {
		return wsRoot{ws, list[i].Root}
	}
	return wsRoot{name: ws}
}

// graphWS is one workspace's graph file, as read and written.
type graphWS struct {
	file    string
	conf    graphConf
	version string // as last read or written; "" while there is no file
	user    graphConf
	read    bool
	// unread is why the file there could not be read, a mistake in it say: nothing is written over it,
	// conf is what the views go on with, and it is read again whenever it is asked for
	unread  error
	waiting []func(*graphWS) // asked while the files are read
	writing bool             // a write is under way: one write at a time, each from the last version
	again   bool             // changed while it was: written once more after it
}

// absoluteFiles reads and writes a file on the daemon's disk by its absolute path (core's
// ReadAbsolute and WriteAbsolute: the host's readFile and writeFile).
type AbsoluteFiles interface {
	ReadAbsolute(ctx context.Context, path string) ([]byte, string, error)
	WriteAbsolute(ctx context.Context, path string, content []byte, version string) (string, error)
}

func NewGraphStore(c feature.Core, files AbsoluteFiles, userFile string) *GraphStore {
	now := uint64(time.Now().UnixNano())
	return &GraphStore{c: c, files: files, userFile: userFile, byWS: map[wsRoot]*graphWS{}, rnd: rand.New(rand.NewPCG(now, now>>17|1))}
}

// with runs fn with ws's graph file once it is read: at once when it has been. Nothing for a
// workspace the daemon does not list. The file is the one at ws's root as last listed. One that
// can't be read is handed on too, with the groups it had when it last could (graphWS.unread).
func (s *GraphStore) with(ws string, fn func(*graphWS)) {
	key := wsRootNow(s.c, ws)
	if key.root == "" {
		return
	}
	g := s.byWS[key]
	if g == nil {
		g = &graphWS{file: GraphFile(key.root)}
		s.byWS[key] = g
	}
	if g.read {
		fn(g)
		return
	}
	g.waiting = append(g.waiting, fn)
	if len(g.waiting) > 1 {
		return // being read
	}
	type readBack struct {
		conf, user graphConf
		version    string
		err        error // the workspace's file's
		userErr    error
	}
	file, userFile := g.file, s.userFile
	s.c.Go(func(ctx context.Context) any {
		var r readBack
		b, version, err := s.files.ReadAbsolute(ctx, file)
		switch {
		case err == nil:
			r.version = version
			r.conf, r.err = parseGraphConf(b)
		case feature.Code(err) != rpc.CodeNotFound: // none yet is no groups
			r.err = err
		}
		if userFile != "" {
			if b, err := os.ReadFile(userFile); err == nil {
				if u, err := parseGraphConf(b); err == nil {
					r.user = u
				} else {
					r.userErr = err
				}
			}
		}
		return r
	}, func(v any) {
		r := v.(readBack)
		if r.userErr != nil {
			s.c.Failed(s.c.Trf("autodoc.notice.graphstore_gui.the_graph_groups", userFile), r.userErr) // the views go on with what read
		}
		if r.err == nil {
			g.conf, g.version, g.read = r.conf, r.version, true
		} else if g.unread == nil || g.unread.Error() != r.err.Error() { // told once, and not at every map
			s.c.Failed(s.c.Trf("autodoc.notice.graphstore_gui.the_graph_groups", file), r.err)
		}
		g.unread, g.user = r.err, r.user
		waiting := g.waiting
		g.waiting = nil
		for _, fn := range waiting {
			fn(g)
		}
	})
}

// unread is why at's graph file could not be read when it was last asked for; nil when it was, or
// was not asked for yet. Until it reads, nothing is written over it.
func (s *GraphStore) unread(at wsRoot) error {
	if s == nil || s.byWS[at] == nil {
		return nil
	}
	return s.byWS[at].unread
}

// pathsOf is ws's files as the host lists them, taken as a request is made: the workspace in use's,
// and none for another. A request's reply comes after the file is read, when another workspace
// may be in use, whose files must never become ws's folder groups.
func (s *GraphStore) pathsOf(ws string) []string {
	if ws != s.c.Workspace() {
		return nil
	}
	return slices.Clone(s.c.Files().Paths)
}

// groups hands done view's groups in ws: the file's, or, with none, its first groups (the user's,
// then one a type of types and one a folder of the workspace's files, as they were when it was
// asked), each a colour legible on ground, written into the file.
func (s *GraphStore) Groups(ws, view string, types []string, ground color.NRGBA, done func([]Group)) {
	paths := s.pathsOf(ws)
	s.with(ws, func(g *graphWS) {
		if list := g.conf.Groups(view); list != nil {
			done(list)
			return
		}
		list := initialGroups(view, g.conf, g.user, groupQueries(types, paths), ground, s.rnd)
		if len(list) == 0 {
			done(nil) // no schema types and no folders: nothing to write
			return
		}
		s.saveTo(g, view, list)
		done(list)
	})
}

// addMissing hands done view's groups in ws with a group added for each type of types and each
// folder no group of them queries (its files as they were when it was asked), written into the file.
func (s *GraphStore) AddMissing(ws, view string, current []Group, types []string, ground color.NRGBA, done func([]Group)) {
	paths := s.pathsOf(ws)
	s.with(ws, func(g *graphWS) {
		if g.unread != nil {
			done(current)
			return
		}
		have := map[string]bool{}
		for _, x := range current {
			have[x.Query] = true
		}
		var missing []string
		for _, q := range groupQueries(types, paths) {
			if !have[q] {
				missing = append(missing, q)
			}
		}
		pal := g.conf.palette()
		if len(pal) == 0 {
			pal = g.user.palette()
		}
		list := append(slices.Clone(current), initGroups(missing, pal, ground, s.rnd)...)
		s.saveTo(g, view, list)
		done(list)
	})
}

// save writes list as view's groups in the file of ws as it is now, and runs then once the file is
// read and the write begun, or refused (unread).
func (s *GraphStore) save(ws, view string, list []Group, then func()) {
	s.with(ws, func(g *graphWS) {
		s.saveTo(g, view, list)
		then()
	})
}

// saveTo writes list as view's groups in g's file, the palette in with them when the file names
// none, so the file says what a new group takes its colour from. What is made of a file read goes
// back into that one: by the time it is read, the workspace's name may be another root's.
func (s *GraphStore) saveTo(g *graphWS, view string, list []Group) {
	g.conf.setGroups(view, list)
	if len(g.conf.Palette) == 0 {
		g.conf.Palette = g.user.Palette
		if len(g.conf.Palette) == 0 {
			for _, c := range groupPalette {
				g.conf.Palette = append(g.conf.Palette, hexOf(c))
			}
		}
	}
	s.write(g)
}

// write puts g's groups in its file: after the write under way, when there is one, so each write
// carries the version the one before it left. A file that couldn't be read is left as it is: what it
// holds isn't known, and would be lost.
func (s *GraphStore) write(g *graphWS) {
	if g.unread != nil {
		return
	}
	if g.writing {
		g.again = true
		return
	}
	g.writing = true
	content, file, version := []byte(g.conf.format()), g.file, g.version
	s.c.Go(func(ctx context.Context) any {
		v, err := s.files.WriteAbsolute(ctx, file, content, version)
		if err != nil {
			return err
		}
		return v
	}, func(v any) {
		g.writing = false
		switch v := v.(type) {
		case string:
			g.version = v
		case error:
			s.c.Failed(s.c.Trf("autodoc.notice.graphstore_gui.save_the_graph_groups", file), v)
			if feature.Code(v) == rpc.CodeConflict { // changed on disk: read again before another write
				g.read, g.again = false, false
				return
			}
		}
		if g.again {
			g.again = false
			s.write(g)
		}
	})
}
