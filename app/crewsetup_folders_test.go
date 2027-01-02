package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/config"
)

// TestAutodocsFoldersAreItsOwn: its state, the usual folder of its config, and the commands, the plugins and
// the themes beside the config it runs with; that config's own folder apart, since the user may keep it among their work.
func TestAutodocsFoldersAreItsOwn(t *testing.T) {
	usual, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	mine := filepath.Join(work, "autodoc.toml")
	if err := os.WriteFile(mine, []byte("# the user's own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for configPath, folder := range map[string]string{"": filepath.Dir(usual), mine: work} {
		own, configDir, err := autodocsFolders(configPath)
		if err != nil || configDir != folder {
			t.Errorf("%q: the config's folder %q, %v; want %q", configPath, configDir, err, folder)
		}
		want := []string{filepath.Dir(usual), filepath.Join(folder, "lua"), filepath.Join(folder, "plugins"), filepath.Join(folder, "themes")}
		if len(own) == 0 || !filepath.IsAbs(own[0]) || !slices.Equal(own[1:], want) {
			t.Errorf("%q: %q", configPath, own)
		}
		if slices.Contains(own, work) {
			t.Errorf("%q: the user's own folder is AutoDoc's: %q", configPath, own)
		}
	}
}
