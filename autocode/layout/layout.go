// Package layout is AutoCode's screen: AutoDoc's own, taken from the AutoDoc it is linked with, with
// AutoCode's pieces put in it and what AutoCode cannot do yet left out. So it names only what that
// AutoDoc can do.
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

// without are the lines of AutoDoc's menus that do nothing here: AutoCode runs no agents yet.
var without = []struct{ what, line string }{
	{"Go › Inbox", `            MenuItem { text: qsTrId("autodoc.main.inbox"); onTriggered: App.openInbox() }`},
	{"Go › Agent permissions", `            MenuItem { text: qsTrId("autodoc.main.agent_permissions"); onTriggered: App.openGrants() }`},
	{"Go › Agent", `            MenuItem { text: qsTrId("autodoc.main.agent"); checkable: true; checked: App.agentShown; onTriggered: App.toggleAgent() }`},
	{"System › Agent profiles", `            MenuItem { text: qsTrId("autodoc.main.agent_profiles"); onTriggered: App.openAgentProfiles() }`},
	{"System › Set up an agent", `            MenuItem { text: qsTrId("autodoc.main.set_up_an_agent"); onTriggered: App.openAgentSetup() }`},
}

// Main is autodoc, AutoDoc's layout (tui.MainQML), with AutoCode's pieces in it and the menu entries it
// goes without left out. An error names the one whose place is not there, or is there more than once.
func Main(autodoc []byte) ([]byte, error) {
	out := autodoc
	for _, w := range without {
		if n := bytes.Count(out, []byte(w.line+"\n")); n != 1 {
			return nil, fmt.Errorf("AutoDoc's layout has %d places for %s, not one", n, w.what)
		}
		out = bytes.Replace(out, []byte(w.line+"\n"), nil, 1)
	}
	for _, p := range pieces {
		if n := bytes.Count(out, []byte(p.before)); n != 1 {
			return nil, fmt.Errorf("AutoDoc's layout has %d places for %s, not one", n, p.what)
		}
		out = bytes.Replace(out, []byte(p.before), append(bytes.Clone(p.qml), p.before...), 1)
	}
	return out, nil
}
