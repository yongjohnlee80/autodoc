package feature

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/yongjohnlee80/autodoc/core/manifests"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
)

// THE COMMAND CATALOG (docs/decisions/plugins.md#one-command-catalog) — every command a user can
// run, wherever it was declared: AutoDoc's own, a feature's, a Lua script's (autodoc.command) and a
// plugin's ([[commands]]). The editor's ':' prompt, F1's COMMANDS, the keys (Key.Cmd), SPC p and
// Lua's autodoc.run all read it, so a command declared once is reachable from each.
//
// Only what a person would invoke is here: a menu row, a key, a verb. The App.* handlers stay the
// document's wiring (tui/commands.go); an entry's Run calls the same function as its App.* twin.
//
// An id is <subject>.<action>, lower-case and dotted:
//
//	subject  what the command acts on, one word: file, search, find, explorer, links, terminal,
//	         agent, panel, workspace, view, editor, notices, todos, prefs, plugins, help, app
//	action   what it does to it, words joined by _: open, toggle, new, save, open_recent
//
// so file.open, todos.open, terminal.toggle, find.clear. Two namespaces are owned: lua.<name> is
// Lua's alone (lua.upper), plugin.<plugin>.<id> that plugin's alone (plugin.tetris.new). A feature
// may use neither.
//
// A ':' name (an entry's Verb or one of its Aliases) has exactly one owner at a time. A built-in
// or a feature's entry takes no name golib's own verbs have (w, q, x…) and none another entry has,
// or the program does not start. A Lua command takes any name, golib's too, as it always could:
// the name moves to it, and only that name — the entry it came from keeps its id and its other
// names, and gets the name back when the Lua command goes. The editor's registry
// (widget.Commands) is kept in step: each entry is registered under the names it owns.
//
// # Concurrency Model
//
//   - Ownership: loop-owned, as the editor core it registers into: every method runs on the UI
//     loop, the registry's build (before the program runs) excepted.

// Source is where an entry was declared.
type Source string

const (
	SourceBuiltin Source = "builtin" // AutoDoc's own, not yet a feature of its own (legacy)
	SourceFeature Source = "feature" // a Feature's Catalog()
	SourceLua     Source = "lua"     // autodoc.command{…}
	SourcePlugin  Source = "plugin"  // a manifest's [[commands]]
)

// Entry is one user command, wherever it was declared.
type Entry struct {
	ID     string // stable, dotted: "file.open", "lua.upper", "plugin.tetris.new"
	Source Source // set by whoever adds it: the registry, the Lua engine, the plugins
	Owner  string // the feature's Name(), the Lua file, or the plugin's name
	Title  string // what a card and F1 call it: "open a document"
	// Verb is its ':' name ("terminal"); "" when ':' does not reach it. Aliases are more ':' names
	// ("term"), and need a Verb.
	Verb    string
	Aliases []string
	Args    string // ':' completion's help: "<term>"
	Help    string // one line
	// Twin is the QML its App.* twin is invoked with ("App.openTodos()"), when it has one: a key
	// running it is the entry's key, as F1 lists it.
	Twin string
	Run  func(Invocation) error // on the UI loop
	// UserOnly is an entry that runs code, launches a path, fetches and writes without asking, or
	// changes what scripts may do: the user's to run, refused to a gated script however it gets
	// there (autodoc.run, ed:run, its key or row). See
	// docs/decisions/contract.md#user-only-commands.
	UserOnly bool
	// Path is an entry that opens or saves a path a gated script names: it holds a gated run to the
	// workspace itself, through the daemon's bounds
	// (docs/decisions/contract.md#path-commands-run-within-the-workspace).
	Path bool
	// Complete is what ':' Tab offers for its arguments (golib's Command.Complete); nil for none
	Complete func(editor.CompleteContext) []string
}

// Invocation is how an entry was run: what ':' passes, so nothing is lost on the way.
type Invocation struct {
	Name string   // the verb as typed, an alias say, without the bang; "" for a key or autodoc.run
	Args []string // the words after the verb; a key's or autodoc.run's arguments
	Line string   // everything after the verb, as typed: ":find two words" is "two words"
	Bang bool     // the verb ended in '!'
	// Core is the editor a Lua command's ed wraps: ':' passes its own, every other run the
	// program's attached editor.
	Core *editor.EditorCore
}

// Cataloged is a Feature with user commands. The registry sets each entry's Source and Owner.
type Cataloged interface{ Catalog() []Entry }

// errUnknownCommand is catalog.run's answer to an id no entry has: "unknown: <id>".
var ErrUnknownCommand = errors.New("unknown")

// commandID is an id's shape: a lower-case first word, then dotted words.
var commandID = manifests.CommandID

// SourceEditor is the source of a command that is golib's editor's own, as the lists of commands say it.
const SourceEditor = "editor"

// takenOver are golib's verbs AutoDoc's own entries replace: find and nohl are the page's find
// (tui/find.go), so ':' and / share one.
var TakenOver = map[string]bool{"find": true, "nohl": true}

// golibVerbs are the names of golib's own verbs an entry may not take (a Lua command excepted).
var golibVerbs = func() map[string]bool {
	m := map[string]bool{}
	for _, c := range editor.DefaultCommands() {
		for _, n := range append([]string{c.Name}, c.Aliases...) {
			m[n] = true
		}
	}
	return m
}()

// catalog is the program's entries: the features' at start, then Lua's and plugins' as they
// register.
type Catalog struct {
	byID  map[string]*Entry
	Order []string
	Names map[string]string // ':' name → the id of the entry owning it
	// the editor's registry, kept in step, and the core every run outside ':' is given; nil before
	// attach
	Cmds     *editor.Commands
	core     *editor.EditorCore
	attached []*editor.Commands  // every attached editor's: a program of several registers the entries in each
	synced   map[string][]string // the names each entry is registered under in cmds
	// tr is an entry's English in the UI's language (Host.trOr); nil keeps English
	Tr func(id, english string) string
	// changed hears every add and remove: F1 is made from the catalog
	Changed func()
	// gated is whether a run beginning now acts for a gated script, not the user (the host's
	// authorityNow); nil runs everything as the user's
	Gated func() bool
}

func NewCatalog() *Catalog {
	return &Catalog{byID: map[string]*Entry{}, Names: map[string]string{}, synced: map[string][]string{}}
}

// declared are e's ':' names: its verb, then its aliases.
func (e *Entry) Declared() []string {
	if e.Verb == "" {
		return nil
	}
	return append([]string{e.Verb}, e.Aliases...)
}

// who is how a refusal names an entry's owner.
func (e *Entry) who() string {
	switch e.Source {
	case SourceLua:
		return "Lua's " + e.Owner
	case SourcePlugin:
		return "the plugin " + e.Owner + "'s"
	case SourceBuiltin:
		return "AutoDoc's"
	}
	return e.Owner + "'s"
}

// validVerb is a ':' name golib takes: letters, digits, - and _, and not a number.
func validVerb(n string) bool {
	_, err := editor.NewCommands(editor.Command{Name: n, Run: func(editor.CommandContext) error { return nil }})
	return err == nil
}

// check is why e cannot be added, nil when it can. A Lua entry replaces its own id.
func (c *Catalog) Check(e *Entry) error {
	// the names first: a Lua command's id is made from its name, so a bad name is said as one
	for _, n := range e.Declared() {
		if !validVerb(n) {
			return fmt.Errorf("tui: %q is not a ':' name: letters, digits, - and _, and not all digits", n)
		}
	}
	switch {
	case !commandID.MatchString(e.ID):
		return fmt.Errorf("tui: the command id %q: want dotted lower-case words, file.open", e.ID)
	case e.Run == nil:
		return fmt.Errorf("tui: the command %s has nothing to run", e.ID)
	}
	lua, plugin := strings.HasPrefix(e.ID, "lua."), strings.HasPrefix(e.ID, "plugin.")
	switch e.Source {
	case SourceLua:
		if !lua {
			return fmt.Errorf("tui: the Lua command %s: a Lua id is lua.<name>", e.ID)
		}
	case SourcePlugin:
		if !strings.HasPrefix(e.ID, "plugin."+e.Owner+".") {
			return fmt.Errorf("tui: the command %s: the plugin %s's ids are plugin.%s.<id>", e.ID, e.Owner, e.Owner)
		}
		if e.Verb != "" || len(e.Aliases) > 0 {
			return fmt.Errorf("tui: the plugin command %s: a plugin's command has no ':' name", e.ID)
		}
	default:
		if lua || plugin {
			return fmt.Errorf("tui: the command %s: lua.* is Lua's and plugin.* the plugins'", e.ID)
		}
	}
	if prev := c.byID[e.ID]; prev != nil && !(e.Source == SourceLua && prev.Source == SourceLua) {
		return fmt.Errorf("tui: the command %s is both %s and %s", e.ID, prev.who(), e.who())
	}
	if e.Verb == "" && len(e.Aliases) > 0 {
		return fmt.Errorf("tui: the command %s has aliases and no verb", e.ID)
	}
	seen := map[string]bool{}
	for _, n := range e.Declared() {
		switch owner := c.Names[n]; {
		case seen[n]:
			return fmt.Errorf("tui: the command %s names :%s twice", e.ID, n)
		case e.Source == SourceLua:
		case golibVerbs[n] && !(e.Source == SourceBuiltin && TakenOver[n]):
			return fmt.Errorf("tui: the command %s: :%s is the editor's own", e.ID, n)
		case owner != "" && owner != e.ID:
			return fmt.Errorf("tui: :%s is both %s (%s) and %s (%s)", n, c.byID[owner].who(), owner, e.who(), e.ID)
		}
		seen[n] = true
	}
	return nil
}

// add adds e, or refuses it whole: its id, its verb and every alias are checked before any is
// taken. A Lua entry replaces the Lua entry with its id.
func (c *Catalog) Add(e Entry) error {
	if err := c.Check(&e); err != nil {
		return err
	}
	affected := map[string]bool{e.ID: true}
	if c.byID[e.ID] != nil {
		c.Drop(e.ID, affected)
	}
	c.byID[e.ID] = &e
	c.Order = append(c.Order, e.ID)
	for _, n := range e.Declared() {
		if prev := c.Names[n]; prev != "" {
			affected[prev] = true // a Lua command takes the name, and only it
		}
		c.Names[n] = e.ID
	}
	c.sync(affected)
	return nil
}

// remove takes the entry of id out: a plugin uninstalled. Its names go back to the first entry
// still declaring them.
func (c *Catalog) Remove(id string) {
	if c.byID[id] == nil {
		return
	}
	affected := map[string]bool{id: true}
	c.Drop(id, affected)
	c.sync(affected)
}

// drop forgets id, giving its names back, and notes the entries that changed.
func (c *Catalog) Drop(id string, affected map[string]bool) {
	delete(c.byID, id)
	c.Order = slices.DeleteFunc(c.Order, func(o string) bool { return o == id })
	var freed []string
	for n, owner := range c.Names {
		if owner == id {
			freed = append(freed, n)
		}
	}
	for _, n := range freed {
		delete(c.Names, n)
		for _, o := range c.Order {
			if slices.Contains(c.byID[o].Declared(), n) {
				c.Names[n] = o
				affected[o] = true
				break
			}
		}
	}
}

// owned are the names id owns now, in the order it declares them.
func (c *Catalog) Owned(id string) []string {
	e := c.byID[id]
	if e == nil {
		return nil
	}
	return slices.DeleteFunc(e.Declared(), func(n string) bool { return c.Names[n] != id })
}

// entries are every entry, in the order they were added.
func (c *Catalog) Entries() []*Entry {
	out := make([]*Entry, len(c.Order))
	for i, id := range c.Order {
		out[i] = c.byID[id]
	}
	return out
}

// lookup is the entry of id, nil for none.
func (c *Catalog) Lookup(id string) *Entry {
	if c == nil {
		return nil
	}
	return c.byID[id]
}

// attach registers the entries' names in core's command line, and gives every run outside ':'
// core.
func (c *Catalog) Attach(core *editor.EditorCore) {
	if c == nil {
		return // a host built without its options (tests)
	}
	c.Use(core)
	if c.Cmds = core.Commands(); !slices.Contains(c.attached, c.Cmds) {
		c.attached = append(c.attached, c.Cmds)
	}
	all := map[string]bool{}
	for _, id := range c.Order {
		all[id] = true
	}
	c.sync(all)
}

// Use gives every run outside ':' core: the page's editor, which is another as the keyboard goes to
// another of its splits.
func (c *Catalog) Use(core *editor.EditorCore) {
	if c != nil {
		c.core = core
	}
}

// sync re-registers the affected entries in the attached editors' registries, each under the names it owns,
// and tells changed. Every old registration goes before any new one is made, so a name moving
// from one entry to another is never removed with its new owner.
// syncAll registers every entry again: the command line's help in the UI's language, after a change of it.
func (c *Catalog) SyncAll() {
	if c == nil {
		return
	}
	all := make(map[string]bool, len(c.Order))
	for _, id := range c.Order {
		all[id] = true
	}
	c.sync(all)
}

func (c *Catalog) sync(affected map[string]bool) {
	if c.Cmds != nil {
		for id := range affected {
			for _, cmds := range c.attached {
				cmds.Remove(c.synced[id]...)
			}
			delete(c.synced, id)
		}
		for _, id := range c.Order {
			own := c.Owned(id)
			if !affected[id] || len(own) == 0 {
				continue
			}
			e := c.byID[id]
			// Set: a Lua command replaces golib's verb of its name, as it always has
			help := e.Help
			if c.Tr != nil && help != "" {
				help = c.Tr("autodoc.cmd."+id+".help", help)
			}
			cmd := editor.Command{Name: own[0], Aliases: own[1:], Args: e.Args, Help: help, Complete: e.Complete,
				Run: func(x editor.CommandContext) error {
					if err := c.userOnly(e); err != nil {
						return err
					}
					return e.Run(Invocation{Name: x.Name, Args: x.Args, Line: x.Line, Bang: x.Bang, Core: x.Core})
				}}
			for _, cmds := range c.attached {
				_ = cmds.Set(cmd)
			}
			c.synced[id] = own
		}
	}
	if c.Changed != nil {
		c.Changed()
	}
}

// run runs the entry of id with args, as a key, autodoc.run or a plugin's host.call does: on the
// attached editor, its line the arguments joined.
func (c *Catalog) Run(id string, args []string) error {
	e := c.Lookup(id)
	if e == nil {
		return fmt.Errorf("%w: %s", ErrUnknownCommand, id)
	}
	defer renamePanic(id) // a panic says which command it came out of (tui/crash.go)
	if err := c.userOnly(e); err != nil {
		return err
	}
	return e.Run(Invocation{Args: args, Line: strings.Join(args, " "), Core: c.core})
}

// userOnly refuses a UserOnly entry to a run that a gated script's invocation makes: the one place
// every route to an entry (':', a key, autodoc.run, a plugin's host.call) goes through.
func (c *Catalog) userOnly(e *Entry) error {
	if !e.UserOnly || c.Gated == nil || !c.Gated() {
		return nil
	}
	return fmt.Errorf("%s is the user's to run: a script may not", e.ID)
}

// builtin is an entry that runs fn, the function its twin's App.* command runs.
func Builtin(id, title, twin string, fn func()) Entry {
	return Entry{ID: id, Title: title, Help: title, Twin: twin, Run: func(Invocation) error { fn(); return nil }}
}
