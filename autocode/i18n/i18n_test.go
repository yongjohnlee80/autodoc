package i18n

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/autocode/start"
	"github.com/yongjohnlee80/autodoc/autocode/tree"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

var (
	message = regexp.MustCompile(`(?s)<message id="([^"]+)">.*?<translation>([^<]+)</translation>`)
	used    = regexp.MustCompile(`"(autocode\.[a-z][a-zA-Z0-9_.]*)"`)
)

// TestEveryLanguageHasEveryText: each catalog has the ids the program uses, and no other, and they
// are the languages AutoDoc has.
func TestEveryLanguageHasEveryText(t *testing.T) {
	want := map[string]bool{}
	err := filepath.WalkDir("..", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || strings.HasSuffix(p, "_test.go") || filepath.Ext(p) != ".go" && filepath.Ext(p) != ".qml" {
			return err
		}
		b, err := os.ReadFile(p)
		for _, m := range used.FindAllStringSubmatch(string(b), -1) {
			want[m[1]] = true
		}
		return err
	})
	if err != nil || len(want) == 0 {
		t.Fatalf("%d ids found: %v", len(want), err)
	}
	for _, k := range slices.Concat((*start.Page).Keys(nil), (*tree.Tree).Keys(nil)) { // AutoCode's own, on a card of AutoDoc's
		want["autodoc.key."+feature.SlugOf(k.Does)] = true
	}
	theirs, err := filepath.Glob("../../tui/qml/i18n/autodoc_*.xml")
	if err != nil || len(theirs) == 0 {
		t.Fatalf("AutoDoc's catalogs: %d, %v", len(theirs), err)
	}
	again := map[string][]string{} // by catalog
	for _, f := range theirs {
		name := strings.Replace(filepath.Base(f), "autodoc_", "autocode_", 1)
		b, err := Files.ReadFile(name)
		if err != nil {
			t.Error(err)
			continue
		}
		var got []string
		for _, m := range message.FindAllStringSubmatch(string(b), -1) {
			if strings.HasPrefix(m[1], "autodoc.") && !want[m[1]] { // said in AutoCode's words, in the place of AutoDoc's
				again[name] = append(again[name], m[1])
				if theirs := message.FindAllStringSubmatch(string(read(t, f)), -1); !slices.ContainsFunc(theirs, func(o []string) bool { return o[1] == m[1] && o[2] != m[2] }) {
					t.Errorf("%s has %s, which AutoDoc hasn't, or says in the same words", name, m[1])
				}
				continue
			}
			if got = append(got, m[1]); !want[m[1]] {
				t.Errorf("%s has %s, which nothing uses", name, m[1])
			}
		}
		for id := range want {
			if !slices.Contains(got, id) {
				t.Errorf("%s has no %s", name, id)
			}
		}
	}
	for name, ids := range again { // or a language would say one of them in AutoDoc's words
		if en := again["autocode_en.xml"]; !slices.Equal(slices.Sorted(slices.Values(ids)), slices.Sorted(slices.Values(en))) {
			t.Errorf("%s says %d of AutoDoc's texts in AutoCode's words, and the English catalog others: %d\n%q\n%q", name, len(ids), len(en), ids, en)
		}
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
