package tui

import (
	"bytes"
	"fmt"
	"strings"
)

// THE SPLITS IN THE LAYOUT — main.qml declares the page's frame once. For a program whose page can be split
// (Product.Splits), the frame is written once for each split into a SplitPanes, every one with the ids and the
// sources of its own (pageSplit.source), and over them a row with the files' tabs, which is shown while there
// are two splits or more. The program then arranges them (splits.go). They are written here and not made of a
// component, since a component's ids are its own and the host could not find the editors in it.

const (
	splitFrom = "            // ---- the page's frame, written once for each split (tui/splitlayout.go) ----\n"
	splitTo   = "            // ---- end of the page's frame ----\n"
)

// The least cells of a split, which are the page's: main.qml's editorWindow.
const splitMinWidth, splitMinHeight = 40, 8

// withSplits is src with n splits; as it is for one, and for a layout without the marks (a test's own).
func withSplits(src []byte, n int) []byte {
	before, rest, ok := bytes.Cut(src, []byte(splitFrom))
	frame, after, done := bytes.Cut(rest, []byte(splitTo))
	if n < 2 || !ok || !done {
		return src
	}
	var out bytes.Buffer
	out.Write(before)
	fmt.Fprintf(&out, "            Flex {\n            direction: Tui.Vertical\n            TabStrip { id: %s; visible: App.splitMany }\n"+
		"            SplitPanes { id: %s; Layout.fillHeight: true; lines: false; minimumWidth: %d; minimumHeight: %d\n", splitTabs, splitPanes, splitMinWidth, splitMinHeight)
	for i := range n {
		out.WriteString(splitFrame(string(frame), splitID(i)))
	}
	out.WriteString("            }\n            }\n")
	out.Write(after)
	return withSplitKeys(out.Bytes())
}

// splitFrame is frame, the first split's, with the names of split id.
func splitFrame(frame, id string) string {
	s := pageSplit{id: id}
	pairs := []string{
		"            Frame {\n", "            Frame {\n                id: " + s.pane() + "\n",
		"id: " + firstSplit + "\n", "id: " + id + "\n",
		`"` + firstSplit + `"`, `"` + id + `"`,
		`keyScope: "autodoc.page"`, `onActiveFocusChanged: App.splitFocused("` + id + `", active); keyScope: "autodoc.page"`,
	}
	for _, name := range splitSources {
		pairs = append(pairs, "App."+name, s.source(name))
	}
	if id != firstSplit {
		pairs = append(pairs, "focus: true\n", "\n") // the keyboard starts in the first
	}
	return strings.NewReplacer(pairs...).Replace(frame)
}
