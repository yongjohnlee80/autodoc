package tui

import (
	"bytes"
	"slices"
	"strings"

	"github.com/yongjohnlee80/golib/tui/widget/editor"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE SPLITS' KEYS, in a program that has them (Product.Splits). SPC c opens their card, and with Vim's keys
// Ctrl+W does, wherever a widget leaves it: the page, the explorer, a tree. With a text editor's keys Ctrl+W
// picks the workspace, as everywhere else, and in Vim's Insert mode it is the editor's own. SPC | - and \ split
// and go on without the card.
//
// AutoDoc's own files have none of it: a program's window is given the two cards made from its key catalog
// (splitCards), and the menu's rows and Ctrl+W's meaning in its layout (withSplitKeys).

const splitCard = "splitCard"

type splitKeys struct{ h *Host }

func (splitKeys) Name() string          { return "splits" }
func (splitKeys) State() map[string]any { return nil }

func (k splitKeys) Commands() map[string]feature.Command {
	return map[string]feature.Command{
		"App.splitRight":  feature.None(func() { k.h.openSplit(false) }),
		"App.splitDown":   feature.None(func() { k.h.openSplit(true) }),
		"App.nextSplit":   feature.None(k.h.nextSplit),
		"App.closeSplit":  feature.None(k.h.closeSplit),
		"App.onlySplit":   feature.None(k.h.onlySplit),
		"App.equalSplits": feature.None(k.h.equalSplits),
		"App.moveSplit":   feature.OneString("h, j, k or l", k.h.moveSplit),
		"App.splitKey":    feature.None(k.h.splitKey),
		// an editor's scope says that the keyboard came or went (splitlayout.go)
		"App.splitFocused": feature.StringAndBool("an Editor's id, and whether the keyboard is in it", k.h.splitFocused),
	}
}

// Catalog is the splits' verbs of the command line, by Vim's names, and the rest by their ids.
func (k splitKeys) Catalog() []feature.Entry {
	h := k.h
	entry := func(id, title, verb string, aliases []string, help string, run func()) feature.Entry {
		return feature.Entry{ID: id, Title: title, Verb: verb, Aliases: aliases, Help: help, Run: func(feature.Invocation) error { run(); return nil }}
	}
	return []feature.Entry{
		entry("split.right", "split right", "vsplit", []string{"vs"}, "the same file in a split to the right", func() { h.openSplit(false) }),
		entry("split.down", "split down", "split", []string{"sp"}, "the same file in a split below", func() { h.openSplit(true) }),
		entry("split.close", "close the split", "close", []string{"clo"}, "close this split; its file stays open", h.closeSplit),
		entry("split.only", "close the other splits", "only", []string{"on"}, "close the other splits; their files stay open", h.onlySplit),
		entry("split.next", "the next split", "", nil, "", h.nextSplit),
		entry("split.equal", "splits of one size", "", nil, "", h.equalSplits),
		entry("quit.all", "quit, whatever the splits", "qall", []string{"qa"}, "quit, however many splits there are", h.quit),
	}
}

func (splitKeys) Keys() []feature.Key {
	on := func(seq, show, does, run string, also ...string) feature.Key {
		return feature.Key{Card: splitCard, Seq: seq, Also: also, Show: show, Does: does, Run: run}
	}
	return []feature.Key{
		{Card: feature.Leader, Seq: "c", Show: "c", Does: "splits…", Opens: splitCard, Group: feature.GroupWindow},
		// listed on the splits' card, where they do the same
		{Card: feature.Leader, Seq: "|", Show: "|", Run: "App.splitRight()"},
		{Card: feature.Leader, Seq: "-", Show: "-", Run: "App.splitDown()"},
		{Card: feature.Leader, Seq: `\`, Show: `\`, Run: "App.nextSplit()"},
		on("v", "v |", "split right", "App.splitRight()", "|"),
		on("s", "s -", "split down", "App.splitDown()", "-"),
		on("w", `w \`, "the next split", "App.nextSplit()", `\`, "Ctrl+W"),
		on("c", "c q", "close the split", "App.closeSplit()", "q"),
		on("o", "o", "close the other splits", "App.onlySplit()"),
		on("=", "=", "splits of one size", "App.equalSplits()"),
		on("h", "h j k l", "the split that way", `App.moveSplit("h")`, "Ctrl+H"),
		on("j", "h j k l", "", `App.moveSplit("j")`, "Ctrl+J"),
		on("k", "h j k l", "", `App.moveSplit("k")`, "Ctrl+K"),
		on("l", "h j k l", "", `App.moveSplit("l")`, "Ctrl+L"),
	}
}

func (splitKeys) Cards() []feature.Card {
	return []feature.Card{{ID: splitCard, View: "SplitCard", Title: "SPC c — splits", Back: feature.Leader,
		Help: "THE SPLITS' CARD (SPC c; Ctrl+W with Vim's keys)", OwnQ: true}}
}

// splitKey is Ctrl+W where a widget leaves it: the splits' card with Vim's keys, else the workspaces.
func (h *Host) splitKey() {
	if h.core.Keyset() == editor.KeysetVim {
		h.open(splitCard)
		return
	}
	h.pickWorkspace()
}

// splitCards are the views whose keys the splits change or add, by their files: SPC's card and the splits' own.
func (h *Host) splitCards() map[string]string {
	out := map[string]string{}
	for _, id := range []string{feature.Leader, splitCard} {
		if c, ok := h.keys.Card(id); ok {
			keys := slices.DeleteFunc(h.keys.On(id), func(k feature.Key) bool { // the program's layout has put it there itself
				return strings.Contains(string(h.layoutSrc), strings.TrimSpace(feature.Shortcuts([]feature.Key{k}, "", id)))
			})
			out["views/"+c.View+".qml"] = feature.CardQML(c, keys)
		}
	}
	return out
}

// splitRows are the View menu's.
const splitRows = `            MenuItem { text: qsTrId("autodoc.main.split_right"); onTriggered: App.splitRight() }
            MenuItem { text: qsTrId("autodoc.main.split_down"); onTriggered: App.splitDown() }
            MenuItem { text: qsTrId("autodoc.main.split_close"); enabled: App.splitMany; onTriggered: App.closeSplit() }
            MenuItem { text: qsTrId("autodoc.main.split_only"); enabled: App.splitMany; onTriggered: App.onlySplit() }
            MenuItem { text: qsTrId("autodoc.main.split_equal"); enabled: App.splitMany; onTriggered: App.equalSplits() }
            MenuSeparator {}
`

// withSplitKeys is src, a layout with splits, with their card, Ctrl+W theirs, and their rows in the View menu, when
// it has none: a program with menus of its own may have put them where they belong there.
func withSplitKeys(src []byte) []byte {
	rows := splitRows
	if bytes.Contains(src, []byte("onTriggered: App.splitRight()")) {
		rows = ""
	}
	for _, r := range [][2]string{
		{`{ sequence: keyId("autodoc.window.pickWorkspace"); onActivated: App.pickWorkspace() }`, `{ sequence: keyId("autodoc.window.pickWorkspace"); onActivated: App.splitKey() }`},
		{"    BufferCard { id: buffer }\n", "    BufferCard { id: buffer }\n    SplitCard { id: " + splitCard + " }\n"},
		{"            title: qsTrId(\"autodoc.main.view\")\n", "            title: qsTrId(\"autodoc.main.view\")\n" + rows},
	} {
		src = bytes.Replace(src, []byte(r[0]), []byte(r[1]), 1)
	}
	return src
}
