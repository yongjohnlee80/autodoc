// Package layout is AutoCode's screen: AutoDoc's own, taken from the AutoDoc it is linked with, with
// AutoCode's menus in the place of AutoDoc's, and AutoCode's pieces put in it.
package layout

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"slices"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

var (
	//go:embed menu.qml
	menu []byte
	//go:embed tree.qml
	tree []byte
	//go:embed start.qml
	start []byte
)

type piece struct {
	what   string
	before string
	qml    []byte
}

// pieces are AutoCode's, each put before the one place in AutoDoc's layout that reads before.
var pieces = []piece{
	{"the project's tree", "        Panel {\n            id: explorer\n", tree},
	{"the start page", "    Recent { id: recent }\n", start},
}

// The menus of AutoDoc's menu bar are all between these two: AutoCode's take their place (menu.qml).
const (
	menusFrom = "        Menu {\n            title: qsTrId(\"autodoc.main.file\")\n"
	menusTo   = "        // the dock, the bar's corner"
)

// leader is SPC's card in AutoDoc's layout. Its file has the keys that AutoDoc knows.
const leader = "    Leader { id: leader }\n"

// Main is autodoc, AutoDoc's layout (tui.MainQML), with AutoCode's menus in the place of its own, AutoCode's pieces
// in it, and keys, AutoCode's own, on SPC's card. An error names the one whose place is not there, or is there more
// than once.
func Main(autodoc []byte, keys []feature.Key) ([]byte, error) {
	for _, mark := range []string{menusFrom, menusTo} {
		if n := bytes.Count(autodoc, []byte(mark)); n != 1 {
			return nil, fmt.Errorf("AutoDoc's layout has %d places for the menus, not one", n)
		}
	}
	from, to := bytes.Index(autodoc, []byte(menusFrom)), bytes.Index(autodoc, []byte(menusTo))
	if to < from {
		return nil, errors.New("AutoDoc's layout has its menu bar's corner before the menus")
	}
	out := slices.Concat(autodoc[:from], menu, autodoc[to:])
	card := "    Leader {\n        id: leader\n" + feature.Shortcuts(keys, "        ", feature.Leader) + "    }\n"
	for _, p := range append(slices.Clone(pieces), piece{"the keys on SPC's card", leader, []byte(card)}) {
		if n := bytes.Count(out, []byte(p.before)); n != 1 {
			return nil, fmt.Errorf("AutoDoc's layout has %d places for %s, not one", n, p.what)
		}
		if p.before != leader { // that one is replaced
			p.qml = append(bytes.Clone(p.qml), p.before...)
		}
		out = bytes.Replace(out, []byte(p.before), p.qml, 1)
	}
	return out, nil
}
