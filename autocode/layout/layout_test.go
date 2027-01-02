package layout

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/autocode/i18n"
	"github.com/yongjohnlee80/autodoc/tui"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// TestMain: outside its menus AutoDoc's layout keeps every line it had, in its order, with the pieces between; and a
// place that is gone, or there twice, is an error that names what it is for.
func TestMain(t *testing.T) {
	key := []feature.Key{{Card: feature.Leader, Seq: "Shift+P", Show: "P", Does: "open a project", Run: "App.openProject()"}}
	for _, window := range []bool{false, true} {
		own := tui.MainQML(window)
		got, err := Main(own, key)
		if err != nil {
			t.Fatal(err)
		}
		const mine = "    Leader {\n        id: leader\n        Shortcut { sequence: keyId(\"autodoc.leader.openProject\"); onActivated: { leader.close(); App.openProject() } }\n    }\n"
		if n := bytes.Count(got, []byte(mine)); n != 1 {
			t.Errorf("window %v: SPC's card with the key is in it %d times", window, n)
		}
		rest := bytes.Replace(got, []byte(mine), []byte(leader), 1)
		for what, qml := range map[string][]byte{"the menus": menu, pieces[0].what: pieces[0].qml, pieces[1].what: pieces[1].qml} {
			if n := bytes.Count(got, qml); n != 1 {
				t.Errorf("window %v: %s is in it %d times", window, what, n)
			}
			rest = bytes.Replace(rest, qml, nil, 1)
		}
		from, to := bytes.Index(own, []byte(menusFrom)), bytes.Index(own, []byte(menusTo))
		if !bytes.Equal(rest, slices.Concat(own[:from], own[to:])) {
			t.Errorf("window %v: without AutoCode's it is not AutoDoc's layout less its menus", window)
		}
		for before, what := range map[string]string{menusFrom: "the menus", menusTo: "the menus", leader: "the keys on SPC's card", pieces[0].before: pieces[0].what, pieces[1].before: pieces[1].what} {
			for n, src := range map[string][]byte{"0": bytes.Replace(own, []byte(before), nil, 1), "2": append(bytes.Clone(own), before...)} {
				if _, err := Main(src, key); err == nil || !strings.Contains(err.Error(), n+" places for "+what) {
					t.Errorf("%s places for %s: %v", n, what, err)
				}
			}
		}
	}
}

// TestTheMenusEndAfterTheyBegin: an AutoDoc whose menu bar has its corner first is an error, and never a layout with
// what lies between the two cut out or doubled.
func TestTheMenusEndAfterTheyBegin(t *testing.T) {
	if got, err := Main([]byte(menusTo+"\n"+menusFrom), nil); err == nil || got != nil || !strings.Contains(err.Error(), "before the menus") {
		t.Errorf("the corner before the menus: %q, %v", got, err)
	}
}

// leftOut are the commands of AutoDoc's menus that AutoCode's have not, each with why.
var leftOut = map[string]string{
	"openInbox":              "AutoCode runs no agents yet",
	"openGrants":             "AutoCode runs no agents yet",
	"toggleAgent":            "AutoCode runs no agents yet",
	"openAgentProfiles":      "AutoCode runs no agents yet",
	"openAgentSetup":         "AutoCode runs no agents yet",
	"openCrewBridges":        "AutoCode runs no agents yet",
	"setMermaidEngine":       "for the diagrams of notes: AutoDoc's",
	"previewDiagram":         "for the diagrams of notes, which the Rendered view draws",
	"toggleResults":          "a table for plugins that ask a database: they open it",
	"openTutorial":           "AutoDoc's tutorial",
	"toggleWindowProfiling":  "for working on AutoDoc",
	"toggleBackendProfiling": "for working on AutoDoc",
	"captureCPUProfile":      "for working on AutoDoc",
	"openProfileFolder":      "for working on AutoDoc",
}

var (
	command = regexp.MustCompile(`onTriggered: (?:App\.)?([a-zA-Z.]+)\(`)
	title   = regexp.MustCompile(`(?m)^( *)Menu \{\n *title: qsTrId\("([^"]+)"\)`)
	label   = regexp.MustCompile(`(?m)^( *)MenuItem \{ text: qsTrId\("([^"]+)"\)`)
	views   = regexp.MustCompile(`MenuItem \{ text: qsTrId\("(autodoc\.gui\.relations\.[a-z_]+)"\)`)
)

func commands(qml []byte) map[string]bool {
	out := map[string]bool{}
	for _, m := range command.FindAllSubmatch(qml, -1) {
		out[string(m[1])] = true
	}
	return out
}

// TestEveryRowOfAutoDocsIsDecided: a command in AutoDoc's menus is in AutoCode's too, or left out with a reason. One
// that AutoDoc adds is red here until somebody has decided.
func TestEveryRowOfAutoDocsIsDecided(t *testing.T) {
	own := tui.MainQML(true)
	theirs := commands(own[bytes.Index(own, []byte(menusFrom)):bytes.Index(own, []byte(menusTo))])
	ours := commands(menu)
	for _, c := range slices.Sorted(maps.Keys(theirs)) {
		if why := leftOut[c]; ours[c] == (why != "") {
			t.Errorf("%s: in AutoCode's menus %t, left out for %q", c, ours[c], why)
		}
	}
	for c := range leftOut {
		if !theirs[c] {
			t.Errorf("%s is left out, and is not in AutoDoc's menus", c)
		}
	}
	if len(theirs) < 50 {
		t.Errorf("only %d commands were found in AutoDoc's menus", len(theirs))
	}
	if !bytes.Contains(menu, []byte("            // ---- the relation views' menu items (the GUI's) ----\n")) {
		t.Error("the line that the GlobeMap's and the Mindmap's rows are put after is gone")
	}
}

// texts are a catalog's translations.
func texts(t *testing.T, fsys fs.FS, name string) map[string]string {
	t.Helper()
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatal(err)
	}
	var ts struct {
		Messages []struct {
			ID   string `xml:"id,attr"`
			Text string `xml:"translation"`
		} `xml:"context>message"`
	}
	if err := xml.Unmarshal(b, &ts); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, m := range ts.Messages {
		out[m.ID] = m.Text
	}
	return out
}

// TestEveryMenusLettersAreItsOwn: in each language every menu and every row has a letter, and none is twice in the bar
// or in a menu, with the rows that the relation views add.
func TestEveryMenusLettersAreItsOwn(t *testing.T) {
	autodoc := os.DirFS("../../tui/qml/i18n")
	names, err := fs.Glob(autodoc, "autodoc_*.xml")
	if err != nil || len(names) < 6 {
		t.Fatalf("AutoDoc's catalogs: %q, %v", names, err)
	}
	added, err := os.ReadFile(filepath.FromSlash("../../tui/relationviews_gui.go"))
	if err != nil {
		t.Fatal(err)
	}
	// where: a menu, by its title and how deep it is
	type at struct {
		menu string
		ids  []string
	}
	menus := []*at{{menu: "the bar"}}
	stack := map[int]*at{0: menus[0]}
	for _, line := range strings.SplitAfter(strings.ReplaceAll(string(menu), "Menu {\n", "Menu {\x00"), "\n") {
		line = strings.ReplaceAll(line, "\x00", "\n")
		if m := title.FindStringSubmatch(line); m != nil {
			depth := (len(m[1]) - 8) / 4
			stack[depth].ids = append(stack[depth].ids, m[2])
			stack[depth+1] = &at{menu: m[2]}
			menus = append(menus, stack[depth+1])
		} else if m := label.FindStringSubmatch(line); m != nil {
			depth := (len(m[1]) - 8) / 4
			stack[depth].ids = append(stack[depth].ids, m[2])
		} else if strings.Contains(line, "the relation views' menu items") {
			for _, m := range views.FindAllStringSubmatch(string(added), -1) {
				stack[1].ids = append(stack[1].ids, m[1])
			}
		}
	}
	if got := len(menus[0].ids); got != 9 {
		t.Errorf("the bar has %d menus: %q", got, menus[0].ids)
	}
	for _, name := range names {
		text := texts(t, autodoc, name)
		maps.Copy(text, texts(t, i18n.Files, strings.Replace(name, "autodoc_", "autocode_", 1)))
		for _, m := range menus {
			seen := map[string]string{}
			for _, id := range m.ids {
				_, after, ok := strings.Cut(text[id], "&")
				if !ok || after == "" {
					t.Errorf("%s: %s: %s has no letter: %q", name, m.menu, id, text[id])
					continue
				}
				letter := strings.ToLower(string([]rune(after)[0]))
				if other := seen[letter]; other != "" {
					t.Errorf("%s: %s: %s and %s are both %s", name, m.menu, other, id, letter)
				}
				seen[letter] = id
			}
		}
	}
	if testing.Verbose() {
		for _, m := range menus {
			fmt.Println(m.menu, m.ids)
		}
	}
}
