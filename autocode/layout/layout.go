// Package layout is AutoCode's screen: AutoDoc's own, taken from the AutoDoc it is linked with, with
// AutoCode's menus in the place of AutoDoc's, and AutoCode's pieces put in it.
package layout

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"slices"
)

var (
	//go:embed menu.qml
	menu []byte
	//go:embed tree.qml
	tree []byte
	//go:embed start.qml
	start []byte
)

// pieces are AutoCode's, each put before the one place in AutoDoc's layout that reads before.
var pieces = []struct {
	what   string
	before string
	qml    []byte
}{
	{"the project's tree", "        Panel {\n            id: explorer\n", tree},
	{"the start page", "    Recent { id: recent }\n", start},
}

// The menus of AutoDoc's menu bar are all between these two: AutoCode's take their place (menu.qml).
const (
	menusFrom = "        Menu {\n            title: qsTrId(\"autodoc.main.file\")\n"
	menusTo   = "        // the dock, the bar's corner"
)

// Main is autodoc, AutoDoc's layout (tui.MainQML), with AutoCode's menus in the place of its own, and AutoCode's
// pieces in it. An error names the one whose place is not there, or is there more than once.
func Main(autodoc []byte) ([]byte, error) {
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
	for _, p := range pieces {
		if n := bytes.Count(out, []byte(p.before)); n != 1 {
			return nil, fmt.Errorf("AutoDoc's layout has %d places for %s, not one", n, p.what)
		}
		out = bytes.Replace(out, []byte(p.before), append(bytes.Clone(p.qml), p.before...), 1)
	}
	return out, nil
}
