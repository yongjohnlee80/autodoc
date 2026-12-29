//go:build unix

package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// TestCrewSetupPrintsTheAgentsSetup: `autodoc --config F crew setup --kind K` prints crew.SetupFor's
// answer as JSON, AutoDoc's own files in F's data folder; the profile's environment is the one it
// runs under, read and never printed back; a missing kind, a stray argument, an unknown host, or
// an --env (a profile's variable on the command line, which any user can read) is usage (exit 2).
func TestCrewSetupPrintsTheAgentsSetup(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	data := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "c.toml")
	if err := os.WriteFile(cfg, []byte("[server]\ndata_dir = \""+data+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run1 := func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := run(t.Context(), append([]string{"--config", cfg}, args...), Options{Version: "v1.2.3"}, &out, &errOut)
		return code, strings.TrimSpace(out.String()), errOut.String()
	}
	t.Setenv("OPENCODE_CONFIG_CONTENT", `{"theme":"x"}`)
	t.Setenv("CLAUDE_CONFIG_DIR", "/accounts/work/.claude")
	code, out, errOut := run1("crew", "setup", "--kind", "opencode")
	if code != 0 {
		t.Fatalf("crew setup --kind opencode: exit %d, %s", code, errOut)
	}
	var s crew.Setup
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("%q: %v", out, err)
	}
	if !strings.Contains(s.Env["OPENCODE_CONFIG_CONTENT"], `"theme":"x"`) ||
		!strings.Contains(s.Env["OPENCODE_CONFIG_CONTENT"], filepath.Join(data, "opencode", crew.OpenCodePluginName)) {
		t.Errorf("OPENCODE_CONFIG_CONTENT %q: want the profile's own value extended with the plugin in --config's data folder", s.Env["OPENCODE_CONFIG_CONTENT"])
	}
	if strings.Contains(out, "/accounts/work") {
		t.Errorf("the profile's environment was printed back: %s", out)
	}
	for _, bad := range [][]string{{"crew", "setup"}, {"crew", "setup", "--kind", "claude", "extra"},
		{"crew", "setup", "--kind", "claude", "--host", "emacs"}, {"crew", "setup", "--kind", "claude", "--env", "CLAUDE_CONFIG_DIR=/x"}} {
		if code, out, _ := run1(bad...); code != 2 || out != "" {
			t.Errorf("%v: exit %d, %q; want usage", bad, code, out)
		}
	}
}

// TestCrewSetupOffersTheMCPServerOnlyToAHostThatRegistersItsMode: without --mail-via mcp a host
// gets the CLI's setup (Claude: the guide's commands allowed, no --mcp-config; OpenCode: no MCP
// server), mail_via cli, so a host that registers no mail_via never has a session allowed the MCP
// tools alone while its notice names the CLI's commands; with it, the kind is given the crew MCP
// server and mail_via mcp. agy, whose mail is MCP alone, is given it either way. A mode that is
// neither is usage.
func TestCrewSetupOffersTheMCPServerOnlyToAHostThatRegistersItsMode(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("PATH", "/nonexistent")
	data := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "c.toml")
	if err := os.WriteFile(cfg, []byte("[server]\ndata_dir = \""+data+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	setup := func(args ...string) crew.Setup {
		t.Helper()
		var out, errOut bytes.Buffer
		if code := run(t.Context(), append([]string{"--config", cfg, "crew", "setup"}, args...), Options{Version: "v1"}, &out, &errOut); code != 0 {
			t.Fatalf("crew setup %v: exit %d, %s", args, code, errOut.String())
		}
		var s crew.Setup
		if err := json.Unmarshal(out.Bytes(), &s); err != nil {
			t.Fatalf("%q: %v", out.String(), err)
		}
		return s
	}
	agent := t.TempDir()
	if s := setup("--kind", "claude", "--host", "nvim"); slices.Contains(s.Argv, "--mcp-config") || !slices.Equal(s.Allow, crew.ClaudeAllow()) || s.MailVia != crew.MailViaCLI {
		t.Errorf("claude without --mail-via: argv %q, allow %q, mail via %v; want the CLI's setup", s.Argv, s.Allow, s.MailVia)
	}
	if s := setup("--kind", "claude", "--host", "nvim", "--mail-via", "mcp", "--agent-dir", agent); !slices.Contains(s.Argv, filepath.Join(agent, crew.ClaudeMCPConfig)) ||
		len(s.FolderFiles) != 1 || !slices.Equal(s.Allow, crew.ClaudeMCPAllow()) || s.MailVia != crew.MailViaMCP {
		t.Errorf("claude with --mail-via mcp: argv %q, folder files %+v, allow %q, mail via %v; want the MCP server's file, its tools alone", s.Argv, s.FolderFiles, s.Allow, s.MailVia)
	}
	// its server is a file of the agent's own folder: a host that gives none keeps the CLI's mail
	if s := setup("--kind", "claude", "--host", "nvim", "--mail-via", "mcp"); slices.Contains(s.Argv, "--mcp-config") || s.MailVia != crew.MailViaCLI {
		t.Errorf("claude with --mail-via mcp and no --agent-dir: argv %q, mail via %v; want the CLI's setup", s.Argv, s.MailVia)
	}
	if s := setup("--kind", "claude", "--host", "nvim", "--mail-via", "cli"); slices.Contains(s.Argv, "--mcp-config") || s.MailVia != crew.MailViaCLI {
		t.Errorf("claude with --mail-via cli: argv %q, mail via %v; want the CLI's setup", s.Argv, s.MailVia)
	}
	if s := setup("--kind", "opencode"); strings.Contains(s.Env["OPENCODE_CONFIG_CONTENT"], `"mcp"`) || s.MailVia != crew.MailViaCLI {
		t.Errorf("opencode without --mail-via: %q, mail via %v; want no MCP server", s.Env["OPENCODE_CONFIG_CONTENT"], s.MailVia)
	}
	if s := setup("--kind", "opencode", "--mail-via", "mcp"); !strings.Contains(s.Env["OPENCODE_CONFIG_CONTENT"], `"mcp"`) || s.MailVia != crew.MailViaMCP {
		t.Errorf("opencode with --mail-via mcp: %q, mail via %v; want the MCP server", s.Env["OPENCODE_CONFIG_CONTENT"], s.MailVia)
	}
	if s := setup("--kind", "agy", "--agent-dir", agent); len(s.FolderFiles) != 2 || s.MailVia != crew.MailViaMCP { // its MCP config, its crew rules
		t.Errorf("agy without --mail-via: folder files %d, mail via %v; want its MCP setup either way", len(s.FolderFiles), s.MailVia)
	}
	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"--config", cfg, "crew", "setup", "--kind", "claude", "--mail-via", "smtp"}, Options{Version: "v1"}, &out, &errOut); code != 2 {
		t.Errorf("--mail-via smtp: exit %d, want usage", code)
	}
}

// TestCrewSetupGivesNoAgentServerToAHostThatCantRunOne: `crew setup --kind codex --agent-dir D
// --no-agent-server` (the window where it can't run an agent's own server) answers no server, the
// Codex taking --no-daemon instead; without the flag, the agent's folder gives it its own server.
func TestCrewSetupGivesNoAgentServerToAHostThatCantRunOne(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	bin := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in --version) echo 'codex-cli 0.0.0-test';; --help) echo '      --no-daemon   Run without the shared background server';; esac\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	setup := func(args ...string) crew.Setup {
		t.Helper()
		var out, errOut bytes.Buffer
		if code := run(t.Context(), append([]string{"crew", "setup", "--kind", "codex", "--host", "window", "--agent-dir", t.TempDir()}, args...), Options{Version: "v1.2.3"}, &out, &errOut); code != 0 {
			t.Fatalf("crew setup %v: exit %d, %s", args, code, errOut.String())
		}
		var s crew.Setup
		if err := json.Unmarshal(out.Bytes(), &s); err != nil {
			t.Fatalf("%q: %v", out.String(), err)
		}
		return s
	}
	if s := setup("--no-agent-server"); len(s.Server) != 0 || !slices.Contains(s.Argv, "--no-daemon") || slices.Contains(s.Argv, "--remote") {
		t.Fatalf("--no-agent-server: server %q, argv %q; want no server, and --no-daemon", s.Server, s.Argv)
	}
	if s := setup(); len(s.Server) == 0 || !slices.Contains(s.Argv, "--remote") {
		t.Fatalf("an agent folder, no flag: server %q, argv %q; want its own server, the TUI on it", s.Server, s.Argv)
	}
}

// TestCrewSetupToldAnOpenCodesCommandGivesItItsOwnServer: `crew setup --kind opencode
// --command-words '["opencode", …]'` (a host saying the words of the agent's command) answers
// --standalone for an OpenCode that takes it, so the agent runs a server of its own, never the
// user's shared one with another agent's identity. Without the words, or for a command that names
// --standalone itself, it answers no flag: OpenCode refuses it twice. Words that are no list of
// strings with a program first are usage (exit 2).
func TestCrewSetupToldAnOpenCodesCommandGivesItItsOwnServer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	bin := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in --version) echo 'opencode v2.5.1';; --help) printf '%s\\n' 'USAGE' '  opencode <subcommand> [flags] [<directory>]' 'FLAGS' '  --standalone            Run with a private server instead of the background service';; esac\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	setup := func(args ...string) (crew.Setup, int, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := run(t.Context(), append([]string{"crew", "setup", "--kind", "opencode", "--host", "window", "--agent-dir", t.TempDir()}, args...), Options{Version: "v1.2.3"}, &out, &errOut)
		var s crew.Setup
		if code == 0 {
			if err := json.Unmarshal(out.Bytes(), &s); err != nil {
				t.Fatalf("%q: %v", out.String(), err)
			}
		}
		return s, code, errOut.String()
	}
	if s, code, msg := setup("--command-words", `["opencode","--model","a b"]`); code != 0 || !slices.Equal(s.Argv, []string{crew.OpenCodeStandalone}) {
		t.Fatalf("told its command: exit %d (%s), argv %q; want --standalone alone", code, msg, s.Argv)
	}
	if s, code, msg := setup(); code != 0 || len(s.Argv) != 0 {
		t.Fatalf("not told its command: exit %d (%s), argv %q; want no flag", code, msg, s.Argv)
	}
	if s, code, msg := setup("--command-words", `["opencode","--standalone"]`); code != 0 || len(s.Argv) != 0 {
		t.Fatalf("a command with --standalone: exit %d (%s), argv %q; want no second one", code, msg, s.Argv)
	}
	for _, words := range []string{"opencode --model x", "[]", `[""]`, `{"program":"opencode"}`, `["opencode",1]`} {
		if _, code, msg := setup("--command-words", words); code != 2 || !strings.Contains(msg, "--command-words") {
			t.Errorf("--command-words %s: exit %d (%s); want usage (2), naming the flag", words, code, msg)
		}
	}
}
