package tui

import (
	"html"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/golib/tui/decl/themes"
)

// language_catalog_test.go: the English catalog's text that AutoDoc keeps in Go tables — the keys
// and cards (feature/keys.go), the commands (the catalog) and help (help.go) — generated from them, as the
// cards' QML is (TestKeysAreGenerated): go test -tags gui ./tui -run TestTheEnglishCatalogHoldsTheGoTables -update.
// The GUI build's tables are the whole of them (a terminal's relation views declare nothing), so
// only it owns the catalog: it writes it and finds an id no table says; the terminal build checks
// that the catalog holds its own tables.

const enCatalog = "qml/i18n/autodoc_en.xml"

// generatedPrefixes are the ids this test owns in the English catalog.
var generatedPrefixes = []string{"autodoc.key.", "autodoc.card.", "autodoc.cmd.", "autodoc.help.", "autodoc.choice.", "autodoc.theme."}

// goTableText is every id the Go tables say, with its English.
func goTableText(t *testing.T) map[string]string {
	t.Helper()
	h := newHost(NewSession("unused", nil), Options{GUI: true}) // a window's: the GUI build adds its views (relationViewFeatures)
	fs := append(h.features(), splitKeys{h})                    // a program's with splits
	r, err := feature.NewRegistry(fs...)
	if err != nil {
		t.Fatal(err)
	}
	k := feature.KeyCatalog(fs)
	out := map[string]string{}
	put := func(id, english string) {
		if english == "" {
			return
		}
		if was, ok := out[id]; ok && was != english {
			t.Errorf("%s says both %q and %q: give one a longer slug", id, was, english)
		}
		out[id] = english
	}
	for _, key := range k.Keys {
		put("autodoc.key."+feature.SlugOf(key.Does), key.Does)
		if feature.ShowWords.MatchString(key.Show) {
			put(feature.ShowPrefix+feature.SlugOf(key.Show), key.Show)
		}
	}
	for _, c := range k.Cards {
		put("autodoc.card."+c.ID+".title", c.Title)
		put("autodoc.card."+c.ID+".help", c.Help)
		put("autodoc.card."+c.ID+".keyhelp", feature.CardKeyHelp(c))
		for _, g := range append(slices.Concat(c.Groups...), feature.GroupMore) {
			put("autodoc.card.group."+feature.SlugOf(g), g)
		}
	}
	for _, e := range r.Catalog.Entries() {
		if e.Source != feature.SourceBuiltin && e.Source != feature.SourceFeature {
			continue // a script's or a plugin's: its own words
		}
		put("autodoc.cmd."+e.ID, e.Title)
		put("autodoc.cmd."+e.ID+".help", e.Help)
	}
	for _, labels := range slices.Concat(slices.Collect(maps.Values(choiceLabels)), slices.Collect(maps.Values(featureChoiceLabels))) {
		for _, l := range labels {
			put("autodoc.choice."+feature.SlugOf(l), l)
		}
	}
	for _, l := range themes.MenuLabels() {
		if l.Text != l.Name {
			put("autodoc.theme."+l.Name, l.Text)
		}
	}
	put("autodoc.help.keys", helpKeys)
	put("autodoc.help.rest", helpRest)
	put("autodoc.help.layout", helpLayout)
	put("autodoc.help.commands", helpCommandsHead)
	for _, g := range helpGroups {
		put("autodoc.help.group."+feature.SlugOf(g.head), g.head)
	}
	return out
}

var tsMessage = regexp.MustCompile(`(?s)<message id="([^"]+)">\s*<source>(.*?)</source>`)

// readEnglish is the English catalog's ids and their source text.
func readEnglish(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile(enCatalog)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, m := range tsMessage.FindAllStringSubmatch(string(b), -1) {
		out[m[1]] = html.UnescapeString(m[2])
	}
	return out
}

// writeEnglish writes the English catalog (englishCatalogText).
func writeEnglish(t *testing.T, msgs map[string]string) {
	t.Helper()
	if err := os.WriteFile(enCatalog, []byte(englishCatalogText(msgs)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// englishCatalogText is the English catalog's text: every id, sorted, its English as source and
// translation.
func englishCatalogText(msgs map[string]string) string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<!DOCTYPE TS>\n<TS version=\"2.1\" language=\"en\">\n<context>\n    <name>autodoc</name>\n")
	for _, id := range slices.Sorted(maps.Keys(msgs)) {
		e := html.EscapeString(msgs[id])
		e = strings.NewReplacer("&#39;", "'", "&#34;", "\"").Replace(e) // as the catalog writes them
		b.WriteString("    <message id=\"" + id + "\">\n        <source>" + e + "</source>\n        <translation>" + e + "</translation>\n    </message>\n")
	}
	b.WriteString("</context>\n</TS>\n")
	return b.String()
}

func generated(id string) bool {
	return slices.ContainsFunc(generatedPrefixes, func(p string) bool { return strings.HasPrefix(id, p) })
}

// The English catalog holds what the Go tables say, each id once and as they say it, and nothing
// they no longer say, which only the GUI build can tell, as its tables are all of them. That the file is
// what -update writes, byte for byte, is TestTheEnglishCatalogIsInOrder's.
func TestTheEnglishCatalogHoldsTheGoTables(t *testing.T) {
	want := goTableText(t)
	have := readEnglish(t)
	// what -update writes: the catalog's own messages, the tables' replacing the generated ones
	written := maps.Clone(have)
	maps.DeleteFunc(written, func(id, _ string) bool { return generated(id) })
	maps.Copy(written, want)
	if *updateKeys {
		if !wholeTables {
			t.Fatal("generate the catalog in the GUI build, whose tables are all of them: go test -tags gui ./tui -run " + t.Name() + " -update")
		}
		writeEnglish(t, written)
		return
	}
	for id, english := range want {
		if got, ok := have[id]; !ok || got != english {
			t.Errorf("%s: the catalog says %q, the tables %q (go test -tags gui ./tui -run %s -update)", id, got, english, t.Name())
		}
	}
	if !wholeTables {
		return
	}
	for id := range have {
		if generated(id) && want[id] == "" {
			t.Errorf("%s is in the catalog, and no table says it (go test -tags gui ./tui -run %s -update)", id, t.Name())
		}
	}
}

// The English catalog is written as its generator writes it, whatever the tables of this build say: its messages in
// order, each once, its English as source and translation. So a message put in the wrong place by hand is found
// without the GUI build.
func TestTheEnglishCatalogIsInOrder(t *testing.T) {
	file, err := os.ReadFile(enCatalog)
	if err != nil {
		t.Fatal(err)
	}
	is, want := strings.Split(string(file), "\n"), strings.Split(englishCatalogText(readEnglish(t)), "\n")
	for i, line := range is {
		if i == len(want) || line != want[i] {
			wants := "nothing more"
			if i < len(want) {
				wants = want[i]
			}
			t.Fatalf("%s:%d is %q, and its generator writes %q there (the order of the ids, one twice, or the escaping): go test -tags gui ./tui -run TestTheEnglishCatalogHoldsTheGoTables -update", enCatalog, i+1, line, wants)
		}
	}
	if len(is) != len(want) {
		t.Errorf("%s ends after %d lines, and its generator writes %d", enCatalog, len(is), len(want))
	}
}
