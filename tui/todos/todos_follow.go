package todos

import "slices"

// ANOTHER PROGRAM'S PANEL FOLLOWS ITS KB (tui/productproject.go). AutoDoc's own shows the store that
// was shown before for as long as it is listed, whichever workspace is entered. Another program works
// in a project beside a KB, which the user changes as they go, and a task has to land in the KB in
// use: so its panel shows that KB's store, and none with no KB. A store the user picks from the
// dropdown, or loads, that is not the KB's is pinned: it stays, marked, until the KB's is picked or it
// is no longer listed.

// FollowKB has the panel follow the KB in use, for another program than AutoDoc.
func (t *Todos) FollowKB() { t.follows = true }

// Entered hears the workspace entered. AutoDoc's own panel lists its store first the next time the
// stores are; another program's follows it now.
func (t *Todos) Entered(ws string) { t.kbIs(ws) }

// NoWorkspace hears that no workspace is in use.
func (t *Todos) NoWorkspace() { t.kbIs("") }

// kbIs makes ws the KB followed, "" for none. What was asked for the one before is dropped, a resolve
// of its store included. Unless a store is pinned, a line open for a write to the store before is
// closed, and nothing is shown until the new one's is listed.
func (t *Todos) kbIs(ws string) {
	if !t.follows || ws == t.kb {
		return
	}
	t.kb = ws
	t.rootsSeq++
	if t.pinned == nil {
		t.closeLines()
		t.cur = nil
		t.selectStore(-1)
		t.c.Set("App.todoHasStore", false)
		t.showStore()
	}
	if t.c.PanelShown(PanelSpec().ID) {
		t.list()
	}
}

// Listed hears that the workspaces were listed. A KB in use under another name with nothing entered
// was renamed: its store, addressed by the name, is listed again under the new one.
func (t *Todos) Listed() {
	ws := t.c.Workspace()
	if !t.follows || ws == t.kb || ws == "" || t.kb == "" {
		return
	}
	was := t.kb
	t.kb = ws
	if t.cur != nil && t.cur.ws == was {
		t.cur.id, t.cur.at, t.cur.ws = "ws:"+ws, ws, ws
	}
	if t.c.PanelShown(PanelSpec().ID) {
		t.list()
	}
}

// followRow is the store to show of stores, by its row: the pinned one while it is listed, and else
// the KB's, first of them when there is a KB; -1 for none. A pinned store that is gone is said.
func (t *Todos) followRow(stores []*todoStore) int {
	if t.pinned != nil {
		pinned := t.pinned
		if i := slices.IndexFunc(stores, func(s *todoStore) bool { return s.same(pinned) }); i >= 0 {
			return i
		}
		t.pinned = nil
		t.closeLines()
		t.c.Notify(t.c.Trf("autodoc.notice.todos.the_pinned_store_is_not_listed", pinned.title()))
	}
	if len(stores) > 0 && stores[0].ws != "" {
		return 0
	}
	return -1
}

// pin keeps s shown whichever KB is in use; the KB's own store is followed, not pinned.
func (t *Todos) pin(s *todoStore) {
	if !t.follows {
		return
	}
	t.pinned = s
	if s.ws != "" {
		t.pinned = nil
	}
}

// markPinned puts the mark on the pinned store's row, and takes it off any other's.
func (t *Todos) markPinned() {
	changed := false
	for _, s := range t.stores {
		on := t.pinned != nil && s.same(t.pinned)
		changed = changed || s.pinned != on
		s.pinned = on
	}
	if changed {
		t.storeRows.Reset(t.stores)
	}
}

// closeLines closes the lines and pickers open for a write to the store shown.
func (t *Todos) closeLines() {
	if t.adding {
		t.adding = false
		t.c.Close("todoNew")
	}
	if t.assigning != nil {
		t.assigning = nil
		t.c.Close(t.assignPick.Dialog)
		t.c.Close("todoAssign")
	}
	if t.statusing != nil {
		t.statusing = nil
		t.c.Close(t.statusPick.Dialog)
	}
	if t.varEditing != nil {
		t.varEditing = nil
		t.c.Close("todoVar")
	}
	if t.labelling != nil {
		t.labelling = nil
		t.c.Close("todoLabel")
	}
}
