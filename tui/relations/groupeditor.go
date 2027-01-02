package relations

import (
	"image/color"
	"slices"
	"strings"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE GROUPS EDITOR — the part of the GlobeMap's and the Mindmap's settings that edits a view's
// groups (groups.go): a row a group, in order; the selected one's query and colour (and, the
// Mindmap's, outline) as fields; add, remove, move up and down, and add a group for each schema
// type and folder no group queries. Each edit is saved to the workspace's graph file
// (graphstore.go) and handed to the view, which draws in it at once. A window's GlobeMap and
// Mindmap have one each; a terminal's Mindmap in cells has its own (mindmap_cells.go).

// GroupEditor is a view's settings' groups editor.
type GroupEditor struct {
	c       feature.Core
	store   *GraphStore
	view    string // viewGlobeMap or viewMindmap
	name    string // the App names' stem: "globe", "mind"
	shapes  bool   // the Mindmap's: a group has an outline
	changed func([]Group)
	read    func(ws string, types []string) // the view's readGroups: the groups of ws as it is now
	ground  func() color.NRGBA              // the view's ground, for a new group's colour

	at    wsRoot // the workspace whose groups list holds, by its root too: its name may pass to another
	list  []Group
	types []string // the workspace's schema types, as graph.map last said
	row   int
	// loading: ws's groups are being read, and every edit is refused until they are listed, so
	// nothing is saved into another workspace's file, nor over ws's before its own are read
	loading bool
	// edits counts the edits made: a read of the groups begun before the last one holds the file as
	// it was before it, older than the list (GlobeMap.readGroups)
	edits uint64
}

// loadingFor binds the editor to at, whose groups are being read: no rows, and no edits, until
// they are listed.
func (e *GroupEditor) loadingFor(at wsRoot) {
	e.at, e.list, e.row, e.loading = at, nil, 0, true
	e.show(e.c.Trf("autodoc.text.mindmap_gui.reading", at.name))
}

// lists reports whether the editor holds at's groups, read already: not those shown in place of a file
// that can't be read, which are asked for again until it can.
func (e *GroupEditor) lists(at wsRoot) bool {
	return e.at == at && !e.loading && e.store.unread(at) == nil
}

// moved reports whether the editor's workspace has another root than its groups were read at: it was
// removed, and its name added again elsewhere. They are another graph file's then, and saved they
// would take the place of those of the new root, so nothing is: the new root's are read and shown.
// So is an edit while the workspace isn't listed, which has no file to go to then: the groups stay.
func (e *GroupEditor) moved() bool {
	now := wsRootNow(e.c, e.at.name)
	if now == e.at {
		return false
	}
	if now.root == "" {
		e.show("")
		return true
	}
	e.loadingFor(now)
	if e.read != nil {
		e.read(now.name, nil)
	}
	return true
}

func (e *GroupEditor) source(s string) string { return "App." + e.name + s }

// listed is the view's groups for at, as read or edited: the dialog shows them.
func (e *GroupEditor) listed(at wsRoot, types []string, list []Group) {
	e.at, e.types, e.list, e.loading = at, types, list, false
	e.show("")
}

// show publishes the rows, the selected group's fields, and note (or the groups' word when "").
func (e *GroupEditor) show(note string) {
	var rows []string
	for _, g := range e.list {
		row := g.Query + "  " + hexOf(g.Colour)
		if e.shapes {
			row += "  " + mindShapeName(g.Shape)
		}
		rows = append(rows, row)
	}
	e.row = min(max(e.row, 0), max(len(e.list)-1, 0))
	query, colour, shape := "", "", 0 // shape: mindShapes' row
	if e.row < len(e.list) {
		g := e.list[e.row]
		query, colour = g.Query, hexOf(g.Colour)
		for k, m := range mindShapes {
			if m.shape == g.Shape {
				shape = k
			}
		}
	}
	if err := e.store.unread(e.at); err != nil && !e.loading {
		note = e.c.Trf("autodoc.text.groupeditor_gui.the_graph_file_can_t_be_read", e.at.name, feature.WireMessage(err))
	}
	if note == "" {
		note = e.c.Trf("autodoc.text.groupeditor_gui.a_document_wears_the_first_group_its_query_match", e.at.name)
	}
	e.c.Set(e.source("GroupRows"), feature.Choices(rows...))
	e.c.Set(e.source("GroupRow"), e.row)
	e.c.Set(e.source("GroupQuery"), query)
	e.c.Set(e.source("GroupColour"), colour)
	e.c.Set(e.source("GroupShape"), shape)
	e.c.Set(e.source("GroupsNote"), note)
}

// edit puts list as the groups: saved, shown, and handed to the view. None is taken while the file
// can't be read, for it would not be saved: the note says so.
func (e *GroupEditor) edit(list []Group) {
	if e.loading || e.moved() {
		return
	}
	if e.store.unread(e.at) != nil {
		e.show("")
		return
	}
	e.edits++
	e.list = list
	if e.store != nil && e.at.name != "" {
		at := e.at
		e.store.save(at.name, e.view, list, func() {
			if e.at == at && e.store.unread(at) != nil { // read again for this save, and it can't be
				e.show("")
			}
		})
	}
	e.show("")
	if e.changed != nil {
		e.changed(list)
	}
}

func (e *GroupEditor) Moved(i int) {
	if i >= 0 && i < len(e.list) && i != e.row {
		e.row = i
		e.show("")
	}
}

// setQuery is the query field, as it is typed: a query that reads applies at once.
func (e *GroupEditor) SetQuery(text string) {
	if e.row >= len(e.list) {
		return
	}
	if _, err := parseGroupQuery(text); err != nil {
		e.c.Set(e.source("GroupsNote"), err.Error())
		return
	}
	list := slices.Clone(e.list)
	list[e.row].Query = strings.TrimSpace(text)
	e.edit(list)
}

// setColour is the colour field, as it is typed: #rrggbb applies at once.
func (e *GroupEditor) SetColour(text string) {
	if e.row >= len(e.list) {
		return
	}
	c, ok := parseHex(strings.TrimSpace(text))
	if !ok {
		e.c.Set(e.source("GroupsNote"), e.c.Tr("autodoc.text.groupeditor_gui.a_group_s_colour_is_rrggbb"))
		return
	}
	list := slices.Clone(e.list)
	list[e.row].Colour = c
	e.edit(list)
}

// setShape is the outline chooser's row i (mindShapes) for the group selected.
func (e *GroupEditor) setShape(i int) {
	if e.row >= len(e.list) || i < 0 || i >= len(mindShapes) {
		return
	}
	list := slices.Clone(e.list)
	list[e.row].Shape = mindShapes[i].shape
	e.edit(list)
}

// add is a new group after the one selected, a tag's for the user to name, in a colour of the
// palette none of the groups wears when there is one, legible on the view's ground.
func (e *GroupEditor) Add() {
	if e.loading {
		return
	}
	ground := e.ground()
	col := OnGround(groupPalette[len(e.list)%len(groupPalette)], ground)
	for _, c := range groupPalette {
		if c = OnGround(c, ground); !slices.ContainsFunc(e.list, func(g Group) bool { return g.Colour == c }) {
			col = c
			break
		}
	}
	at := min(e.row+1, len(e.list))
	e.row = at
	e.edit(slices.Insert(slices.Clone(e.list), at, Group{Query: "tag:#tag", Colour: col}))
}

func (e *GroupEditor) remove() {
	if e.row < len(e.list) {
		e.edit(slices.Delete(slices.Clone(e.list), e.row, e.row+1))
	}
}

// move moves the group selected by d rows: earlier groups win.
func (e *GroupEditor) move(d int) {
	to := e.row + d
	if e.row >= len(e.list) || to < 0 || to >= len(e.list) {
		return
	}
	list := slices.Clone(e.list)
	list[e.row], list[to] = list[to], list[e.row]
	e.row = to
	e.edit(list)
}

// addMissing adds a group for each schema type and folder no group queries.
func (e *GroupEditor) AddMissing() {
	if e.store == nil || e.at.name == "" || e.loading || e.moved() {
		return
	}
	at := e.at
	e.store.AddMissing(at.name, e.view, e.list, e.types, e.ground(), func(list []Group) {
		if e.at != at || e.loading { // bound to another workspace meanwhile: its own groups stand
			return
		}
		if e.store.unread(at) != nil {
			e.show("") // nothing was added: the note says why
			return
		}
		e.list = list
		e.show("")
		if e.changed != nil {
			e.changed(list)
		}
	})
}

// state is the dialog's sources before it first shows.
func (e *GroupEditor) state() map[string]any {
	return map[string]any{
		e.source("GroupRows"): feature.Choices(), e.source("GroupRow"): 0, e.source("GroupQuery"): "",
		e.source("GroupColour"): "", e.source("GroupShape"): 0, e.source("GroupsNote"): "",
	}
}

// commands are the dialog's.
func (e *GroupEditor) commands() map[string]feature.Command {
	return map[string]feature.Command{
		e.source("GroupMoved"):       feature.OneNumber("a row", e.Moved),
		e.source("GroupQuerySet"):    feature.OneString("type:<type>, tag:#<tag> or path:<folder>", e.SetQuery),
		e.source("GroupColourSet"):   feature.OneString("#rrggbb", e.SetColour),
		e.source("GroupShapeSet"):    feature.OneNumber("a row", e.setShape),
		e.source("GroupAdd"):         feature.None(e.Add),
		e.source("GroupRemove"):      feature.None(e.remove),
		e.source("GroupUp"):          feature.None(func() { e.move(-1) }),
		e.source("GroupDown"):        feature.None(func() { e.move(1) }),
		e.source("GroupsAddMissing"): feature.None(e.AddMissing),
	}
}
