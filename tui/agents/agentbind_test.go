package agents

import (
	"slices"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/procenv"
)

// TestOnlyACommandWhoseSetupAsksItsProgramIsBound: the window binds a command to the program its setup is
// told (boundCommand) only where a setup asks the program something its start depends on, an
// OpenCode's and a Codex's, and only when it tells the setup the command's words at all. Any other start runs
// its command as written and tells its setup what it told before.
func TestOnlyACommandWhoseSetupAsksItsProgramIsBound(t *testing.T) {
	env := procenv.Env{"PATH=" + t.TempDir()} // nothing on it: a start that were bound would be refused
	for name, c := range map[string]struct {
		kind    string
		command []string
	}{
		"another kind, told its command":    {crew.KindClaude, []string{"claude", "--model", "x"}},
		"an Antigravity, told its command":  {crew.KindAgy, []string{"agy"}},
		"a Codex told no words":             {crew.KindCodex, nil},
		"an OpenCode told no words":         {crew.KindOpenCode, nil},
		"an OpenCode told an empty command": {crew.KindOpenCode, []string{}},
	} {
		line, told, err := boundCommand(env, env, t.TempDir(), "opencode --model x", c.kind, c.command)
		if err != nil || line != "" || !slices.Equal(told, c.command) {
			t.Errorf("%s: line %q, told %q, %v; want the command as written and its setup told %q", name, line, told, err, c.command)
		}
	}
}
