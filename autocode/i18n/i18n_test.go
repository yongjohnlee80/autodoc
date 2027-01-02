package i18n

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

var (
	message = regexp.MustCompile(`(?s)<message id="([^"]+)">.*?<translation>([^<]+)</translation>`)
	used    = regexp.MustCompile(`"(autocode\.[a-z][a-zA-Z0-9_.]*)"`)
	does    = regexp.MustCompile(`Does: "([^"]+)"`)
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
		for _, m := range does.FindAllStringSubmatch(string(b), -1) {
			want["autodoc.key."+feature.SlugOf(m[1])] = true
		}
		return err
	})
	if err != nil || len(want) == 0 {
		t.Fatalf("%d ids found: %v", len(want), err)
	}
	theirs, err := filepath.Glob("../../tui/qml/i18n/autodoc_*.xml")
	if err != nil || len(theirs) == 0 {
		t.Fatalf("AutoDoc's catalogs: %d, %v", len(theirs), err)
	}
	for _, f := range theirs {
		name := strings.Replace(filepath.Base(f), "autodoc_", "autocode_", 1)
		b, err := Files.ReadFile(name)
		if err != nil {
			t.Error(err)
			continue
		}
		var got []string
		for _, m := range message.FindAllStringSubmatch(string(b), -1) {
			if strings.HasPrefix(m[1], "autodoc.key.") && want[m[1]] { // a key of AutoCode's own on a card of AutoDoc's
				got = append(got, m[1])
				continue
			}
			if strings.HasPrefix(m[1], "autodoc.") { // said in AutoCode's words, in the place of AutoDoc's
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
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
