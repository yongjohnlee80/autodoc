package daemon

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yongjohnlee80/golib/logger"

	"github.com/yongjohnlee80/autodoc/core/index"
	"github.com/yongjohnlee80/autodoc/core/paths"
	"github.com/yongjohnlee80/autodoc/core/schema"
	"github.com/yongjohnlee80/autodoc/core/workspace"
)

// TodoStore is a todo store as the workspaces read the todo registry
// (docs/decisions/todos.md#which-paths-are-graph-only).
type TodoStore struct {
	ID  string // its stable id in the registry
	Dir string // its directory, absolute
	KB  string // the root of the workspace it belongs to (docs/decisions/todos.md#which-workspace-a-store-belongs-to); "" for none
}

// TodoRegistry is what the workspaces read of the todo system: its stores, and the variables of
// every workspace (docs/decisions/todos.md#resolving-refs-in-every-document), by root, "" holding a
// path's in no workspace. A name without a value is left out. Files are where the variables are
// read from: an edit to one, by hand or a git pull, is polled for (varsPoll) and reads the registry
// again.
type TodoRegistry struct {
	Stores []TodoStore
	Vars   map[string]map[string]string
	Files  []string
	// Check is how the todo system judges a task file's frontmatter
	// (docs/decisions/todos.md#tasks-are-checked-by-the-todo-format): a store's documents are checked
	// by it, never by their workspace's KB schema. nil for none.
	Check func(src []byte) schema.Result
	// Effective is what the todo system answers now as the variables of the workspace whose root is
	// root, the ones workspace.vars and todos.vars show: computed apart from Vars, it is compared
	// with them for every served workspace after each read (checkVars). nil: not compared.
	Effective func(ctx context.Context, root string) (map[string]string, error)
}

// varsPoll is how often the registry's variable files are checked for an edit.
const varsPoll = 2 * time.Second

// TodoStores reads the todo registry: the daemon's todo system, wired by the app.
type TodoStores func(ctx context.Context) (TodoRegistry, error)

// registry is the snapshot every workspace's modes read: the stores, longest directory first, and
// each workspace's variables, made once per read so a document's fingerprint is never recomputed.
// Every directory and root in it is in the slash form (core/paths), the form a document's path is
// compared in, so the comparison is exact on every OS: never case-folded, the filesystem's names
// being its identity.
type registry struct {
	stores []TodoStore
	vars   map[string]map[string]string
	files  []string
	roots  []string               // the workspace roots of vars, longest first
	modes  map[string]*index.Vars // vars as a mode's, by root
	check  func([]byte) schema.Result
	// effective is the registry's Effective: never part of what it says (same)
	effective func(ctx context.Context, root string) (map[string]string, error)
}

func newRegistry(r TodoRegistry) *registry { return newRegistryAt(r, nil) }

// newRegistryAt is r's registry with disk, the roots (slash form) of served workspaces configured
// by another spelling than the one their root leads to on the disk, by that spelling: a workspace's
// variables are also its under the disk's spelling, the one its documents are looked up by
// (docs/decisions/todos.md#a-root-is-compared-where-the-disk-says-it-is).
func newRegistryAt(r TodoRegistry, disk map[string]string) *registry {
	g := &registry{files: r.Files, check: r.Check, effective: r.Effective, modes: map[string]*index.Vars{}}
	for _, st := range r.Stores {
		st.Dir, st.KB = paths.Slash(st.Dir), paths.Slash(st.KB)
		g.stores = append(g.stores, st)
	}
	sort.Slice(g.stores, func(i, j int) bool { return len(g.stores[i].Dir) > len(g.stores[j].Dir) })
	if r.Vars != nil {
		g.vars = make(map[string]map[string]string, len(r.Vars))
		for root, vs := range r.Vars {
			g.vars[paths.Slash(root)] = vs
		}
		for configured, there := range disk {
			if vs, ok := g.vars[configured]; ok {
				if _, own := g.vars[there]; !own {
					g.vars[there] = vs
				}
			}
		}
	}
	for root, vs := range g.vars {
		g.modes[root] = index.NewVars(vs)
		if root != "" {
			g.roots = append(g.roots, root)
		}
	}
	sort.Slice(g.roots, func(i, j int) bool { return len(g.roots[i]) > len(g.roots[j]) })
	return g
}

// same reports whether g and o say the same to every workspace.
func (g *registry) same(o *registry) bool {
	return slices.Equal(g.stores, o.stores) && slices.Equal(g.files, o.files) &&
		maps.EqualFunc(g.vars, o.vars, func(a, b map[string]string) bool { return maps.Equal(a, b) })
}

// rootVars are the variables a document directly in the workspace rooted at root (in the slash
// form), in no store, resolves with: varsOf's for a path in no deeper workspace, as a map.
func (g *registry) rootVars(root string) map[string]string {
	for _, r := range g.roots {
		if paths.Under(root, r) {
			return g.vars[r]
		}
	}
	return g.vars[""]
}

// varsOf are the variables a document at abs (in the slash form), in store st (nil for none),
// resolves with: its store's workspace's, or the deepest workspace's holding it, or those of no
// workspace (docs/decisions/todos.md#resolving-refs-in-every-document, the owner rule workspace.of
// answers). nil when the registry gives no variables.
func (g *registry) varsOf(abs string, st *TodoStore) *index.Vars {
	if g.vars == nil {
		return nil
	}
	if st != nil {
		return g.modes[st.KB]
	}
	for _, root := range g.roots {
		if paths.Under(abs, root) {
			return g.modes[root]
		}
	}
	return g.modes[""]
}

// SetTodoStores gives the workspaces the todo registry and reads it at once, so a workspace started
// after it indexes its stores' tasks in their mode from its first pass. Call it once, before OpenAll:
// it starts the reader TodoStoresChanged wakes, which runs until the workspaces' context ends.
func (m *Workspaces) SetTodoStores(list TodoStores) {
	m.mu.Lock()
	m.todoStores = list
	m.storesReader = true
	m.mu.Unlock()
	m.readTodoStores()
	m.varsFilesChanged()
	go func() {
		// NOTE: polled, not watched: a workspace's variable file is a dotfile its patterns may
		// exclude, so the follower may never see it change; the poll stats a few small files.
		poll := time.NewTicker(varsPoll)
		defer poll.Stop()
		for {
			select {
			case <-m.ctx.Done():
				return
			case <-m.storesDirty:
				seen := m.storesWant.Load() // every change asked before this read is in it
				if err := m.rereadTodoStores(); err != nil {
					// not read, or not re-indexed: the waiting verbs are not told it was, and it is
					// read again shortly (their wait is bounded, and logs); a start waiting on the
					// read goes on (readForStart)
					time.AfterFunc(storesRetry, m.signalStores)
					m.storesTriedThrough(seen)
					continue
				}
				m.storesReadThrough(seen)
			case <-poll.C:
				if m.varsFilesChanged() {
					m.rereadTodoStores()
				} else if m.storesDone.Load() == m.storesWant.Load() {
					// no read is asked for: what the index holds is compared again, so a snapshot
					// no read corrects (a read missed) is said within two polls
					m.checkVars()
				}
			}
		}
	}()
}

// varsFilesChanged stats the registry's variable files and reports whether one changed since the
// last call: written, removed or made. The first call records them.
func (m *Workspaces) varsFilesChanged() bool {
	g := m.stores.Load()
	if g == nil {
		return false
	}
	stamps := make(map[string]string, len(g.files))
	for _, f := range g.files {
		if fi, err := os.Stat(f); err == nil {
			stamps[f] = fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
		}
	}
	first := m.varsStamps == nil
	changed := !first && !maps.Equal(stamps, m.varsStamps)
	m.varsStamps = stamps
	return changed
}

// TodoStoresChanged says a store was registered, moved, linked or removed, or a variable changed. It never
// waits: the todo system calls it from its verbs, and reading the registry can write it. The reader
// reads it once for every call made while it was reading.
func (m *Workspaces) TodoStoresChanged() {
	m.storesWant.Add(1)
	m.signalStores()
}

// storesRetry is how soon a read of the registry that failed is tried again.
const storesRetry = time.Second

// signalStores wakes the reader, never waiting.
func (m *Workspaces) signalStores() {
	select {
	case m.storesDirty <- struct{}{}:
	default: // a read is pending already: it sees this change too
	}
}

// storesReadThrough records that every change up to seen has been read, and wakes TodoStoresSettled.
func (m *Workspaces) storesReadThrough(seen int64) {
	m.storesDone.Store(seen)
	m.storesTriedThrough(seen)
}

// storesTriedThrough records that a read was tried for every change up to seen, read or not, and
// wakes TodoStoresSettled and readForStart, which look again at what they wait for.
func (m *Workspaces) storesTriedThrough(seen int64) {
	m.storesTried.Store(seen)
	m.mu.Lock()
	close(m.storesRead)
	m.storesRead = make(chan struct{})
	m.mu.Unlock()
}

// readForStart has the reader read the todo registry again and waits until it has tried: read it
// and re-indexed what it moved, or failed. A start calls it with its workspaces served and held
// (start's held), so the read knows their roots and their first pass resolves every document's
// refs with its workspace's variables (docs/decisions/todos.md#resolving-refs-in-every-document):
// the todo system knows a workspace's root only while it is served. A read that fails is tried
// again shortly, as for any change, and re-indexes what it moves then. With no reader, at once.
func (m *Workspaces) readForStart() {
	m.mu.Lock()
	reading := m.storesReader
	m.mu.Unlock()
	if !reading {
		return
	}
	want := m.storesWant.Add(1)
	m.signalStores()
	for {
		m.mu.Lock()
		read := m.storesRead
		m.mu.Unlock()
		if m.storesTried.Load() >= want {
			break
		}
		select {
		case <-read:
		case <-m.ctx.Done():
			return
		}
	}
	if m.storesDone.Load() < want {
		logger.Warning(m.opts.Log, nil, "the todo registry's read as the workspaces started did not finish (the read, or the re-indexing after it, failed, and is tried again shortly): a workspace may start with the variables read before it, and re-resolves once the read succeeds")
	}
}

// rootChanged has the todo registry read again when rootMoved says a workspace served anew is
// known to it otherwise than the one before.
func (m *Workspaces) rootChanged(was, now *served) {
	if rootMoved(was, now) {
		m.TodoStoresChanged()
	}
}

// rootMoved reports whether now, a workspace served anew, opened where was had not, or the reverse,
// or opened where its root leads elsewhere on the disk (a link pointed at another folder): the
// todo system knows a workspace's root only while it is open, and the registry gives its variables
// under where the root leads (newRegistryAt), so either way the registry read before is not now's.
func rootMoved(was, now *served) bool {
	if (was.err == nil) != (now.err == nil) {
		return true
	}
	return now.err == nil && paths.Slash(diskRoot(was.root, was.canon)) != paths.Slash(diskRoot(now.root, now.canon))
}

// TodoStoresSettled returns once the reader has read every change TodoStoresChanged was told of
// before the call, and re-indexed what it moved, or when ctx ends: what a todo verb that made or
// moved a store waits on, its own locks released, so it answers only when the index and
// doc.validate see the store (read-your-writes). With no reader (no registry given) it returns at
// once.
func (m *Workspaces) TodoStoresSettled(ctx context.Context) error {
	want := m.storesWant.Load()
	for {
		m.mu.Lock()
		reading, read := m.storesReader, m.storesRead
		m.mu.Unlock()
		if !reading || m.storesDone.Load() >= want {
			return nil
		}
		select {
		case <-read:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// rereadTodoStores reads the registry again. When what the workspaces see changed, or the last
// revalidation failed, every served workspace re-indexes the documents whose mode or store changed:
// their indexer version tells them, no file changed
// (docs/decisions/todos.md#which-paths-are-graph-only). It answers why the read or the
// revalidation failed.
func (m *Workspaces) rereadTodoStores() error {
	changed, err := m.readTodoStores()
	if err != nil {
		return err
	}
	m.checkVars()
	if !changed && !m.storesRevalidate {
		return nil
	}
	// a revalidation that failed is done again, the registry unchanged or not: the rows it left
	// were indexed under the old stores, and nothing else touches an idle row again
	m.storesRevalidate = true
	if err := m.revalidateServed(); err != nil {
		return err
	}
	m.storesRevalidate = false
	return nil
}

// revalidateServed revalidates every served workspace (revalidateAll, a test's seam), answering
// the first error.
func (m *Workspaces) revalidateServed() error {
	if m.revalidateAll != nil {
		return m.revalidateAll()
	}
	m.mu.Lock()
	var ids []int64
	for _, s := range m.served {
		ids = append(ids, s.id)
	}
	m.mu.Unlock()
	var first error
	for _, id := range ids {
		if err := m.revalidate(id); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// readTodoStores reads the registry into the snapshot every workspace's modes read, and reports
// whether it changed, or why it could not be read (the workspaces keep the stores they had).
func (m *Workspaces) readTodoStores() (bool, error) {
	m.mu.Lock()
	list := m.todoStores
	disk := map[string]string{}
	for _, s := range m.served {
		if s.err == nil && s.ix != nil {
			if configured, there := paths.Slash(paths.Clean(s.root)), paths.Slash(diskRoot(s.root, s.canon)); there != configured {
				disk[configured] = there
			}
		}
	}
	m.mu.Unlock()
	if list == nil {
		return false, nil
	}
	got, err := list(m.ctx)
	if err != nil {
		logger.Warning(m.opts.Log, err, "reading the todo stores: the workspaces keep the stores they had")
		return false, err
	}
	g := newRegistryAt(got, disk)
	if old := m.stores.Load(); old != nil && old.same(g) {
		return false, nil
	}
	m.stores.Store(g)
	return true, nil
}

// taskCheck is the registry's check of a task file's frontmatter; nil before it is read.
func (m *Workspaces) taskCheck() func([]byte) schema.Result {
	if g := m.stores.Load(); g != nil {
		return g.check
	}
	return nil
}

// storeAt is the todo store holding abs, the innermost one, and the variables abs resolves with;
// nil for none. abs is in either form, the OS's own or the slash form: it is compared in the slash
// form, the registry's.
func (m *Workspaces) storeAt(abs string) (*TodoStore, *index.Vars) {
	g := m.stores.Load()
	if g == nil {
		return nil, nil
	}
	abs = paths.Slash(abs)
	for i, st := range g.stores {
		if paths.Under(abs, st.Dir) {
			return &g.stores[i], g.varsOf(abs, &g.stores[i])
		}
	}
	return nil, g.varsOf(abs, nil)
}

// modes are one workspace's graph_only settings
// (docs/decisions/todos.md#which-paths-are-graph-only), read by its indexer for each path. They
// outlive its restarts, like its schema.
type modes struct {
	m *Workspaces
	// root is where the workspace's root leads on the disk (diskRoot), in the slash form: the
	// spelling the registry's stores and variables carry. Set at each start, once the root is
	// open; nil before the first.
	root atomic.Pointer[string]
	cfg  atomic.Pointer[modeConfig]
}

// setRoot is the root a path's store and variables are looked up under, in either form.
func (h *modes) setRoot(root string) {
	root = paths.Slash(root)
	h.root.Store(&root)
}

// diskRoot is the spelling of a workspace's root the todo registry is compared with: canon, where
// the root leads, or the root as configured when the disk gave none.
func diskRoot(root, canon string) string {
	if canon != "" {
		return canon
	}
	return root
}

// modeConfig is a workspace's graph_only list and todo_search, compiled.
type modeConfig struct {
	list   []string          // as set, the default when the workspace never set one
	user   workspace.Matcher // the patterns a user added: graph-only whatever todo_search says
	todo   bool              // the list holds the default entry, the todo rule's
	search bool              // todo_search: the todo rule makes a path full, not graph-only
}

var todoMatcher = workspace.NewMatcher([]string{workspace.TodoPattern}, nil)

func newModeConfig(list []string, search bool) *modeConfig {
	if list == nil {
		list = workspace.DefaultGraphOnly()
	}
	c := &modeConfig{list: list, search: search}
	var user []string
	for _, p := range list {
		if p == workspace.TodoPattern {
			c.todo = true
		} else {
			user = append(user, p)
		}
	}
	c.user = workspace.NewMatcher(user, nil)
	return c
}

// set replaces the workspace's settings.
func (h *modes) set(list []string, search bool) { h.cfg.Store(newModeConfig(list, search)) }

// mode is path p's mode, first match deciding (docs/decisions/todos.md#which-paths-are-graph-only):
// exclude is the indexer's own Match, before this is asked; a user's graph_only pattern makes it
// graph-only; a todo store's path, by the registry or the default entry, is graph-only when
// todo_search is off (it is on unless the workspace turned it off); anything else is full. A path
// in a store has the store, whatever its mode, and every path the variables of the workspace it
// belongs to.
func (h *modes) mode(p string) index.Mode {
	c := h.cfg.Load()
	var md index.Mode
	var st *TodoStore
	var vars *index.Vars
	if root := h.root.Load(); root != nil {
		st, vars = h.m.storeAt(paths.Join(*root, p))
	}
	if st != nil {
		md.Store = &index.TodoStore{ID: st.ID, Check: h.m.taskCheck()}
	}
	md.Vars = vars
	switch {
	case c.user.Match(p):
		md.GraphOnly = true
	case st != nil || (c.todo && todoMatcher.Match(p)):
		md.GraphOnly = !c.search
	}
	return md
}

// modesFor is workspace id's modes, made on its first start from what the store holds.
func (m *Workspaces) modesFor(id int64, list []string, search bool) *modes {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.modes[id]
	if !ok {
		h = &modes{m: m}
		m.modes[id] = h
	}
	h.set(list, search)
	return h
}

// todoExcluded are the exclude patterns that keep a todo store under root out of the index
// (docs/decisions/todos.md#excluded-todo-stores-are-reported): its tasks open in no workspace, with
// no relations. A store the registry knows is checked by a task file in it; one no route has
// resolved yet is not known.
func (m *Workspaces) todoExcluded(root string, exclude []string) []string {
	g := m.stores.Load()
	if g == nil {
		return nil
	}
	var out []string
	for _, st := range g.stores {
		rel, ok := paths.Rel(paths.Slash(root), st.Dir) // both in the slash form: no OS separator to test
		if !ok || rel == "." {
			continue
		}
		sample := rel + "/open/task.md"
		for _, p := range exclude {
			if workspace.NewMatcher(nil, []string{p}).Excluded(sample) && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// noteTodoExcluded logs, for each served workspace whose excludes keep a todo store out, an event
// and a warning naming the workspace and the patterns
// (docs/decisions/todos.md#excluded-todo-stores-are-reported); its settings offer to index the
// tasks graph-only instead. Logged at every start while the exclusion stands.
func (m *Workspaces) noteTodoExcluded() {
	m.mu.Lock()
	type ws struct {
		id         int64
		name, root string
		exclude    []string
	}
	var all []ws
	for name, s := range m.served {
		all = append(all, ws{s.id, name, diskRoot(s.root, s.canon), s.exclude})
	}
	m.mu.Unlock()
	for _, w := range all {
		if pats := m.todoExcluded(w.root, w.exclude); len(pats) > 0 {
			detail := "exclude " + strings.Join(pats, "; ") + " keeps a todo store out of the index; " +
				"its settings offer to index the tasks graph-only instead"
			logger.Warning(m.opts.Log, nil, logger.Fields{"event": "workspace.todo_excluded", "workspace": w.name,
				"exclude": pats})
			m.event(w.id, "workspace.todo_excluded", detail)
		}
	}
}

// checkVars compares, for every served workspace, the variables its documents resolve with in the
// index (the registry's, by where its root leads) with the ones the todo system answers for it now
// (registry.effective, by its root as configured: what workspace.vars shows). The two are computed
// in different places, so a fault in either, or in when the registry is read, shows here, whatever
// its cause: a disagreement seen by two comparisons in a row is logged as a warning and an event,
// and index.status says it (vars_disagree) until one agrees again
// (docs/decisions/todos.md#resolving-refs-in-every-document). The reader runs it after each read
// and, while no read is asked for, at each poll, so a snapshot that no read ever corrects is said.
// A comparison racing a change (a workspace served, or a variable written, while a read was under
// way) sees a disagreement once; the next comparison, the change's own read or the next poll,
// sees them agree.
func (m *Workspaces) checkVars() {
	g := m.stores.Load()
	if g == nil || g.vars == nil || g.effective == nil {
		return
	}
	type ws struct {
		s                  *served
		name, root, onDisk string
	}
	m.mu.Lock()
	var all []ws
	for name, s := range m.served {
		if s.err == nil && s.ix != nil {
			all = append(all, ws{s, name, paths.Clean(s.root), paths.Slash(diskRoot(s.root, s.canon))})
		}
	}
	m.mu.Unlock()
	whys := make([]string, len(all))
	read := make([]bool, len(all))
	for i, w := range all {
		want, err := g.effective(m.ctx, w.root)
		if err != nil {
			logger.Warning(m.opts.Log, err, "workspace "+w.name+": its variables could not be read to compare with the index's")
			continue
		}
		whys[i], read[i] = varsDiffer(g.rootVars(w.onDisk), want), true
	}
	for i, w := range all {
		if read[i] {
			m.noteVars(w.s, w.name, whys[i])
		}
	}
}

// varsDiffer says how held, the index's variables, differ from want, the todo system's: each name
// whose values differ, in order. "" when they agree. Two spellings of one absolute path agree: a root
// given as C:/kb is C:\kb to the disk, and a ref starts at the same folder by either (core/todo's osAbs).
func varsDiffer(held, want map[string]string) string { return varsDifferFor(held, want, paths.Windows) }

func varsDifferFor(held, want map[string]string, windows bool) string {
	same := func(a, b string) bool {
		return a == b || paths.IsAbsFor(a, windows) && paths.IsAbsFor(b, windows) && paths.SlashFor(a, windows) == paths.SlashFor(b, windows)
	}
	names := map[string]bool{}
	for n := range held {
		names[n] = true
	}
	for n := range want {
		names[n] = true
	}
	var out []string
	for _, n := range slices.Sorted(maps.Keys(names)) {
		if !same(held[n], want[n]) {
			out = append(out, fmt.Sprintf("%s: the index resolves %q, workspace.vars answers %q", n, held[n], want[n]))
		}
	}
	return strings.Join(out, "; ")
}

// noteVars records how s's variables disagree ("" when they agree) for index.status: a disagreement
// once it is seen twice in a row (a variable written while a read was under way is seen once), an
// agreement at once. It logs each new disagreement it records, and an agreement after one. Nothing
// is recorded for a workspace no longer served as s (removed or restarted since it was compared).
func (m *Workspaces) noteVars(s *served, name, why string) {
	m.mu.Lock()
	if m.served[name] != s {
		m.mu.Unlock()
		return
	}
	id := s.id
	was := m.varsDisagree[id]
	said := false
	switch {
	case why == "":
		delete(m.varsDisagree, id)
		delete(m.varsSuspect, id)
	case why == was:
		delete(m.varsSuspect, id)
	case why == m.varsSuspect[id]:
		m.varsDisagree[id] = why
		delete(m.varsSuspect, id)
		said = true
	default:
		m.varsSuspect[id] = why
	}
	m.mu.Unlock()
	switch {
	case said:
		logger.Warning(m.opts.Log, nil, logger.Fields{"event": "workspace.vars_disagree", "workspace": name, "detail": why})
		m.event(id, "workspace.vars_disagree", why)
	case why == "" && was != "":
		logger.Info(m.opts.Log, logger.Fields{"event": "workspace.vars_agree", "workspace": name})
	}
}

// varsDisagreement is how workspace id's variables disagree, for index.status; "" when they agree.
func (m *Workspaces) varsDisagreement(id int64) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.varsDisagree[id]
}
