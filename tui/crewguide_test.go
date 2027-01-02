package tui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// The crew agent's guide and launch: an agent started under the window's crew scope is told its
// CLI's crew and mail procedure, how it registers to be woken among it, and a crew OpenCode agent
// loads AutoDoc's OpenCode plugin, which registers it. Without them only a Claude agent, whose
// SessionStart hook registers it, was ever reachable.

// TestACrewAgentIsToldItsCLIsCrewProcedure: each CLI's agent's AGENTS.md and CLAUDE.md hold the crew
// guide for its own kind (crew.GuideOf), its wake step included, as their first section, at most 25
// lines; an agent outside a crew scope is told none of it.
func TestACrewAgentIsToldItsCLIsCrewProcedure(t *testing.T) {
	for codename, kind := range map[string]string{"codex-one": "codex", "agy-one": "agy", "opencode-one": "opencode", "claude-one": "claude"} {
		t.Run(kind, func(t *testing.T) {
			a, c, _ := crewAgents(t, crewKinds)
			p, _ := a.Profile(codename)
			instance, err := a.StartInstance(p)
			if err == nil {
				awaitStart(t, c, instance)
			}
			if err != nil || !instance.State().Running {
				t.Fatalf("start: %v", err)
			}
			dir := c.panel.configs[instance.State().Tab].Dir
			want := crew.GuideOfVia(kind, instance.State().Setup.MailVia).Markdown // the mode its setup delivered
			for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				g := string(b)
				at, ws := strings.Index(g, "## Mail and your crew\n"), strings.Index(g, "## The workspace\n")
				if at < 0 || !strings.Contains(g, want) {
					t.Fatalf("%s's %s doesn't hold its crew procedure", kind, name)
				}
				// first, under the header, before anything it might read past; and short
				if ws < 0 || at > ws {
					t.Fatalf("%s's %s has its crew section at %d, after the workspace's at %d", kind, name, at, ws)
				}
				section := g[at:]
				section = section[:strings.Index(section[3:], "\n## ")+3]
				if n := strings.Count(section, "\n"); n > 25 {
					t.Fatalf("%s's crew section is %d lines, at most 25", kind, n)
				}
			}
		})
	}
	// each kind's wake step is its own, so the guide names the right command
	for kind, step := range map[string]string{
		"codex": "autodoc crew endpoint --codex-thread", "agy": "autodoc crew bridge --agy",
		"opencode": "OpenCode's AutoDoc plugin registers how you're woken on its own", "claude": "SessionStart",
	} {
		if !strings.Contains(crew.GuideOf(kind).Markdown, step) {
			t.Errorf("%s's guide has no %q", kind, step)
		}
	}
	// outside a crew scope: no crew procedure
	if g := agents.AgentGuide(feature.Workspace{Name: "kb", Root: "/kb"}, "/bin/autodoc", "", "/w/bin/autodoc", "", crew.MailViaCLI); strings.Contains(g, "## Mail and your crew") {
		t.Fatal("an agent outside a crew scope is told the crew procedure")
	}
}

// TestACrewOpenCodeAgentLoadsTheAutoDocPlugin: a crew OpenCode agent starts with its setup's
// OPENCODE_CONFIG_CONTENT (AutoDoc's plugin; on MCP mail its server too); a setup that gives none,
// or one that fails, starts nothing, rather than an agent no mail can reach.
func TestACrewOpenCodeAgentLoadsTheAutoDocPlugin(t *testing.T) {
	const v = `{"plugin":["file:///p/autodoc-crew.js"]}`
	for name, tc := range map[string]struct {
		setup crew.Setup
		err   error
		runs  bool
	}{
		"its setup's env":    {setup: crew.Setup{Env: map[string]string{"OPENCODE_CONFIG_CONTENT": v}}, runs: true},
		"a setup with none":  {setup: crew.Setup{}},
		"a setup that fails": {err: errors.New("crew setup: exit status 1")},
	} {
		t.Run(name, func(t *testing.T) {
			a, c, _ := crewAgents(t, crewKinds)
			seamsOf(a).agentSetupRun = func(string, string, string, []string, []string) (crew.Setup, error) { return tc.setup, tc.err }
			p, _ := a.Profile("opencode-one")
			instance, err := a.StartInstance(p)
			if err != nil {
				t.Fatal(err)
			}
			awaitStart(t, c, instance)
			if instance.State().Running != tc.runs {
				t.Fatalf("running %v, want %v (notes %v)", instance.State().Running, tc.runs, c.notes)
			}
			if tc.runs {
				if args, _, err := startedEnv(a, c, instance); err != nil || !slices.Contains(args, "OPENCODE_CONFIG_CONTENT="+v) {
					t.Fatalf("the spawn: %v, args %v; want the setup's env", err, args)
				}
			}
		})
	}
}

// TestTheWindowAsksTheAgentsOwnCrewSetup: crewSetupOf runs the agent's own autodoc as `crew setup
// --kind K --host window --autodoc <its wrapper> --agent-dir <its folder>` on the TUI's config, in
// the agent's folder, the profile's environment its own: no value of the profile's is on its command
// line, which any user can read. Its answer is the setup, mail_via included; output that is no setup
// is refused.
func TestTheWindowAsksTheAgentsOwnCrewSetup(t *testing.T) {
	rec, agentDir := t.TempDir(), t.TempDir()
	// the agent's own autodoc: this test binary, recording what it was given (setupRecorderEnv), so
	// the cell runs on every OS
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s, err := agents.CrewSetupOf(bin, "/c/autodoc.toml", crew.KindClaude, agentDir, "", nil, []string{"PATH=/usr/bin:/bin", "ANTHROPIC_API_KEY=s3cr3t-value", setupRecorderEnv + "=" + rec})
	if err != nil || s.MailVia != crew.MailViaMCP {
		t.Fatalf("crewSetupOf: %+v %v, want its answer, mail via MCP", s, err)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(rec, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	args := []string{"--config", "/c/autodoc.toml", "crew", "setup", "--kind", "claude", "--host", "window",
		"--autodoc", agents.ShellQuote(bin), "--agent-dir", agentDir} // the build by its path
	if !agents.CanRunAgentServers {
		args = append(args, "--no-agent-server") // where the window can't run an agent's own server (agents.CrewSetupArgs)
	}
	want := strings.Join(append(args, "--mail-via", "mcp"), "\n") + "\n"
	if got := read("args"); got != want {
		t.Errorf("its command line:\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(read("args"), "s3cr3t") || !strings.Contains(read("env"), "ANTHROPIC_API_KEY=s3cr3t-value") {
		t.Error("the profile's value is on the command line, or not in the environment")
	}
	if got := strings.TrimSpace(read("pwd")); got != agentDir {
		t.Errorf("it ran in %q, want the agent's folder %q", got, agentDir)
	}
	if _, err := agents.CrewSetupOf(bin, "", crew.KindClaude, agentDir, "", nil, []string{setupRecorderEnv + "=" + rec, setupAnswerEnv + "=other"}); err == nil {
		t.Error("output that is no setup was taken")
	}
}

// TestTwoAgentsOfOneKindAskTheirOwnSetup: every crew start asks its own setup, with its own folder
// (agy's trust and folder files, an MCP server's command name it), and starts with its own answer:
// nothing one start's setup answered is kept for another's.
func TestTwoAgentsOfOneKindAskTheirOwnSetup(t *testing.T) {
	a, c, _ := crewAgents(t, `[{"name":"One","command":"opencode","codename":"oc-one"},{"name":"Two","command":"opencode","codename":"oc-two"}]`)
	var dirs []string
	seamsOf(a).agentSetupRun = func(kind, dir, workspace string, command, environ []string) (crew.Setup, error) {
		dirs = append(dirs, dir)
		return crew.Setup{Env: map[string]string{"OPENCODE_CONFIG_CONTENT": `{"for":"` + filepath.Base(dir) + `"}`}}, nil
	}
	for _, codename := range []string{"oc-one", "oc-two"} {
		p, _ := a.Profile(codename)
		instance, err := a.StartInstance(p)
		if err != nil {
			t.Fatal(err)
		}
		awaitStart(t, c, instance)
		args, _, err := startedEnv(a, c, instance)
		want := `OPENCODE_CONFIG_CONTENT={"for":"` + filepath.Base(instance.State().Dir) + `"}`
		if err != nil || !slices.Contains(args, want) {
			t.Fatalf("%s's spawn: %v, args %v; want its own setup's %s", codename, err, args, want)
		}
	}
	if len(dirs) != 2 || dirs[0] == dirs[1] {
		t.Fatalf("the setups asked: %q, want one each, with their own folders", dirs)
	}
}

// TestACrewClaudeAgentOnMCPMailStartsWithItsServer: a Claude agent whose setup delivers the crew MCP
// server starts with it named on its command line (--mcp-config and crew.ClaudeMCPConfig's bare
// name, never the JSON, never the folder, whose name holds a scope's encoded ":"), that file in the
// launch's working folder, written private to this user over an earlier run's, holding the
// server's command; its folder's settings allow exactly the
// crew MCP tools, never a guide shell command (least privilege); its guide is the MCP form; and its
// session is registered as reading its mail via MCP, which crew.list says.
func TestACrewClaudeAgentOnMCPMailStartsWithItsServer(t *testing.T) {
	a, c, w := crewAgents(t, crewKinds)
	data := t.TempDir()
	seamsOf(a).agentSetupRun = func(kind, dir, workspace string, command, environ []string) (crew.Setup, error) {
		// an earlier run's file, readable by others: the start replaces it whole, private
		if err := os.WriteFile(filepath.Join(dir, crew.ClaudeMCPConfig), []byte(`{"stale": true}`), 0o644); err != nil {
			return crew.Setup{}, err
		}
		return crew.SetupFor(crew.SetupInput{Kind: kind, Host: crew.HostWindow, Env: map[string]string{"PATH": "/nonexistent"},
			DataDir: data, Dir: dir, AgentDir: dir, Servers: []crew.MCPServer{{Name: crew.MCPServerName,
				Command: []string{filepath.Join(dir, "bin", "autodoc"), "crew", "mcp"}, Tools: crew.MCPToolNames()}}}, "")
	}
	p, _ := a.Profile("claude-one")
	instance, err := a.StartInstance(p)
	if err != nil {
		t.Fatal(err)
	}
	awaitStart(t, c, instance)
	cmd, _, err := startedCmd(a, c, instance)
	args := cmd.Args
	if err != nil || len(args) == 0 {
		t.Fatalf("the spawn: %v, args %v", err, args)
	}
	// the folder's name holds the scope's ":" (escaped "@3A" on Windows), which no command line
	// should carry: a CLI's .cmd shim reads its arguments again through cmd.exe, and a PowerShell line
	// reads an "@" at a word's start as a splat. The command line names the file as the launch's
	// working folder reaches it, its bare name, and never the folder (so the shell carries it on
	// every OS)
	line := args[len(args)-1]
	scope := filepath.Base(filepath.Dir(instance.State().Dir))
	if !strings.ContainsAny(scope, ":@") {
		t.Fatalf("the agent's scope folder %s holds no escaped or colon name: the cell's premise", scope)
	}
	if !strings.Contains(line, "--mcp-config") || strings.Contains(line, "--strict-mcp-config") || strings.Contains(line, "mcpServers") ||
		!strings.Contains(line, crew.ClaudeMCPConfig) || strings.Contains(line, scope) || strings.Contains(line, "%") {
		t.Fatalf("the spawn's line %q: want --mcp-config naming %s by its bare name, never the folder, the JSON or --strict-mcp-config", line, crew.ClaudeMCPConfig)
	}
	// reached from where the program is launched, never re-derived: the file is in its working folder
	config := filepath.Join(cmd.Dir, crew.ClaudeMCPConfig)
	if err := privateFile(config); err != nil {
		t.Errorf("the MCP config is not private to this user: %v", err)
	}
	var mcp struct {
		Servers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if b, err := os.ReadFile(config); err != nil || json.Unmarshal(b, &mcp) != nil || len(mcp.Servers) != 1 ||
		mcp.Servers[crew.MCPServerName].Command != filepath.Join(instance.State().Dir, "bin", "autodoc") || !slices.Equal(mcp.Servers[crew.MCPServerName].Args, []string{"crew", "mcp"}) {
		t.Errorf("the MCP config: %s %v; want the crew server alone, by the agent's autodoc, the earlier run's replaced", b, err)
	}
	b, err := os.ReadFile(filepath.Join(instance.State().Dir, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(b, &settings); err != nil || !slices.Equal(settings.Permissions.Allow, crew.ClaudeMCPAllow()) {
		t.Errorf("the folder's allow %q (%v), want exactly the crew MCP tools %q", settings.Permissions.Allow, err, crew.ClaudeMCPAllow())
	}
	g, err := os.ReadFile(filepath.Join(instance.State().Dir, "AGENTS.md"))
	if err != nil || !strings.Contains(string(g), crew.GuideOfVia(crew.KindClaude, crew.MailViaMCP).Markdown) {
		t.Errorf("the guide isn't the MCP form (%v)", err)
	}
	entries, err := w.d.m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Codename == "claude-one" && e.MailVia != "mcp" {
			t.Errorf("crew.list says claude-one reads its mail via %q, want mcp", e.MailVia)
		}
	}
}

// awaitStart runs what the loop is posted until instance's crew start is answered: a crew start
// continues when its setup and then its registration answer, which post from off the loop.
func awaitStart(t *testing.T, c *identityHost, instance *agents.AgentInstance) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); instance.State().Starting; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the agent's start was never answered")
		}
		c.drainPosts()
	}
}
