// Package layout is AutoCode's screen: AutoDoc's own, taken from the AutoDoc it is linked with, and
// AutoCode's pieces put in it. So it names only what that AutoDoc can do.
package layout

import (
	"bytes"
	_ "embed"
	"fmt"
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
	{"the Project menu", "        Menu {\n            title: qsTrId(\"autodoc.main.go\")\n", menu},
	{"the project's tree", "        Panel {\n            id: explorer\n", tree},
	{"the start page", "    Recent { id: recent }\n", start},
}

// Main is autodoc, AutoDoc's layout (tui.MainQML), with AutoCode's pieces in it. An error names the
// piece whose place is not there, or is there more than once.
func Main(autodoc []byte) ([]byte, error) {
	out := autodoc
	for _, p := range pieces {
		if n := bytes.Count(out, []byte(p.before)); n != 1 {
			return nil, fmt.Errorf("AutoDoc's layout has %d places for %s, not one", n, p.what)
		}
		out = bytes.Replace(out, []byte(p.before), append(bytes.Clone(p.qml), p.before...), 1)
	}
	return out, nil
}
