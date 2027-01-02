package app

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// TestAnAgentIsSetUpOnlyWithAutodocsFoldersKnown: which folders are AutoDoc's own can't be told without its config,
// its state's folder or the config's usual place. Then nothing is answered for the agent, whose sandbox would be
// told of a workspace that nobody held against them, and the error says why.
func TestAnAgentIsSetUpOnlyWithAutodocsFoldersKnown(t *testing.T) {
	work := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(work, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	mine, broken := write("autodoc.toml", "# the user's own\n"), write("broken.toml", "[server\n")
	if own, _, err := autodocsFolders(broken); err == nil || own != nil {
		t.Errorf("a config that can't be read: %q, %v", own, err)
	}
	for _, name := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		t.Setenv(name, "")
	}
	t.Setenv("XDG_DATA_HOME", work) // the data's folder is known, so the setup comes as far as AutoDoc's own
	var out, errs bytes.Buffer
	if code := crewSetupMain(mine, []string{"--kind", "codex", "--workspace", work}, nil, &out, &errs); code != 1 || out.Len() != 0 || !strings.HasPrefix(errs.String(), "autodoc: ") {
		t.Errorf("no home and no state folder: %d, answered %q, said %q", code, out.String(), errs.String())
	}
	t.Setenv("XDG_STATE_HOME", work)
	if own, _, err := autodocsFolders(mine); err == nil || own != nil {
		t.Errorf("no usual place for the config: %q, %v", own, err)
	}
}
