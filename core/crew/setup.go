package crew

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yongjohnlee80/golib/errs"
)

// SetupSince, in an After step's argument, is the agent's start, as Unix seconds.
const SetupSince = "{since}"

// codexRegisterWait is how long a Codex agent's step looks for its thread before it raises the
// session's attention.
const codexRegisterWait = "60s"

// The hosts a setup is for.
const (
	HostWindow = "window" // an AutoDoc window: it writes Claude's settings into the agent's folder
	HostNvim   = "nvim"   // Neovim: it writes nothing into the project, so Claude's go on its command line
)

// SetupInput is what a host knows when it starts a crew agent: its kind, the host it is, the
// command the agent's hooks and plugins run AutoDoc with, and the profile's own environment.
type SetupInput struct {
	Kind    string // crew's kind (KindClaude, KindOpenCode, …)
	Program string // the CLI the agent's command runs, a name looked up on Env's PATH or a path; "" for the kind's own
	// Command is the words of the command the host starts the agent with, the kind's own CLI first,
	// then its arguments as the host's shell reads them. Nil when the host can't say: it doesn't
	// pass them, or the command is not that CLI and its options alone (a variable or a launcher
	// first, a wrapper of another name, more than one command), whose words tell nothing sure of
	// what the CLI is given; such a command a host puts to UnreadCommand before it starts it. A
	// kind whose own flag may stand in a command once only (OpenCode's --standalone) reads them,
	// and adds its flag only where it knows the command lacks it.
	Command []string
	Host    string // HostWindow or HostNvim
	Autodoc string // the command, as a shell reads it, that the hooks run AutoDoc with (a host's wrapper)
	// Env is the environment the agent starts with, the profile's own included: read (its PATH finds
	// the CLI; its OPENCODE_CONFIG_CONTENT is extended), never answered back, since its values may
	// be an account's paths.
	Env     map[string]string
	DataDir string // AutoDoc's data folder, for the config the host runs under: AutoDoc's own files go there
	Dir     string // the agent's folder: where a CLI found on PATH is looked up from
	// AgentDir is the folder its host owns for the agent, where FolderFiles go: a window's agent
	// folder (its cwd), or auto-agents' per-agent folder for Neovim (which passes it as --add-dir),
	// never the user's project.
	AgentDir string
	// Workspace is the folder of the workspace the agent is started for, when it may write there: for
	// Codex alone, whose sandbox is told (codexWrites). "" leaves the sandbox as the user has it.
	Workspace string
	// System is the system this runs on, as Go names it, and Own are AutoDoc's own folders, beside
	// DataDir and AgentDir, whose files say what runs on it: read for Workspace, as is ConfigDir, the
	// folder of AutoDoc's config, which is the user's own where they chose it.
	System    string
	Own       []string
	ConfigDir string
	// Servers are the MCP servers the daemon offers the session (none from a daemon without them): a
	// kind that takes MCP servers delivers each its own way.
	Servers []MCPServer
	// NoAgentServer says the host can't run an agent's own server (a Codex agent's app-server, which
	// a host runs in a process group of its own, which some systems lack): the agent then starts as
	// one with no folder of its own for a server does, and the setup says so.
	NoAgentServer bool
}

// MCPServer is an MCP server a crew session's CLI is given (its tools the crew's own, such as
// `autodoc crew mcp`): its name, its argv, AutoDoc's own env for it (never the profile's), and the
// tools it serves, from which each kind spells its allow rules (agy mcp(<name>/<tool>), Claude
// mcp__<name>__<tool>).
type MCPServer struct {
	Name    string            `json:"name"`
	Command []string          `json:"command"`
	Env     map[string]string `json:"env"`
	Tools   []string          `json:"tools"`
}

// FolderFile is a file a host writes into the agent's own folder (SetupInput.AgentDir): a CLI's
// folder-scoped configuration, never a user-level file and never the user's project. Its Path is
// local (filepath.IsLocal: relative, no "..", nothing outside the folder): SetupFor refuses any
// other. A host writes it private to the user (0600 on Unix, an access list granting only the user
// on Windows), replacing an earlier one, since it may name the session's context.
type FolderFile struct {
	Path    string `json:"path"` // relative to SetupInput.AgentDir
	Content string `json:"content"`
}

// ErrDataDir is a setup asked with a data folder that isn't absolute, or none for a kind that keeps
// a file of AutoDoc's own there: a relative one would land in the process's working folder, which
// may be the user's project.
var ErrDataDir = errs.Sentinel(errs.ErrInvalidArgument, "crew: a setup's data folder must be an absolute path")

// ErrFolderFile is a setup whose folder file would land outside the agent's own folder.
var ErrFolderFile = errs.Sentinel(errs.ErrInvalidArgument, "crew: a folder file's path must stay inside the agent's folder")

// SetupFile is a user-level file a kind needs, outside AutoDoc's folders: reported with its state,
// and installed only by its own command, at the user's say.
type SetupFile struct {
	Path    string `json:"path"`
	State   string `json:"state"`   // installed | stale | missing, by its content
	Install string `json:"install"` // the command that installs or updates it
}

// Setup is everything a host adds to a crew agent's start so that its session comes up reachable
// with nobody acting (docs/decisions/crew.md#wake-acceptance-not-tool-approvals): nothing in it is
// an approval policy, a permission mode, or an allow or deny rule.
type Setup struct {
	Argv    []string          `json:"argv"`    // appended to the CLI's command
	Env     map[string]string `json:"env"`     // AutoDoc's own variables, merged after the profile's
	Files   []SetupFile       `json:"files"`   // user-level files the kind needs, reported, never written here
	Prompts bool              `json:"prompts"` // the setup reports the session's permission prompts: crew.register's prompts
	// Allow is the guide's commands as the kind's CLI allows them (GuideCommands), already in Argv or
	// Env: a window writing Claude's settings itself merges them into the folder's.
	Allow []string `json:"allow"`
	// FolderFiles are written by the host into SetupInput.AgentDir before the CLI starts.
	FolderFiles []FolderFile `json:"folder_files"`
	// After is what the host runs once the agent's CLI has started: each one autodoc's arguments, run
	// detached by the agent's own autodoc in its environment (its session's context), with
	// SetupSince in an argument replaced by the start's Unix time in seconds.
	After [][]string `json:"after"`
	// Server is a process the host runs for the session while its CLI runs (Codex's per-agent
	// app-server): started before the CLI, in a process group of its own, its pid in ServerPidFile
	// under the agent's folder; the CLI started once ServerSocket exists; stopped when the CLI ends
	// or fails to start; and if it ends first, the CLI is stopped, so its session ends. Empty: none.
	Server       []string `json:"server"`
	ServerSocket string   `json:"server_socket,omitempty"` // the path the host waits for, in the agent's folder
	Notices      []string `json:"notices"`                 // what the host should tell the user, once
	// MailVia is how the session reads its mail, by what its setup delivered: MCP only when the
	// kind put the crew MCP server in its start, else the CLI. The host registers the session with it.
	MailVia MailVia `json:"mail_via"`
}

// SetupFor is a crew agent's setup for in (docs/decisions/crew.md#three-modules-and-one-protocol),
// the one source every host asks:
//   - Claude Code: the settings ClaudeSettings builds for the Claude Code on in.Env's PATH, which
//     names only the hook events it knows; with none found, ClaudeFloor's, prompts unreported, and a
//     notice. A Neovim host gets them as --settings; a window writes them into the agent's folder
//     itself, so its Argv holds only --mcp-config, when it takes the crew MCP server.
//   - OpenCode: AutoDoc's plugin, written into in.DataDir (AutoDoc's own folder, so setup writes
//     it), and the OPENCODE_CONFIG_CONTENT that loads it, in.Env's own value extended; no tabs
//     (openCodeWithoutTabs); told its command (in.Command), a server of its own (--standalone)
//     where the OpenCode takes one.
//   - Codex: one step after its start, the agent's autodoc registering the folder's thread, looking
//     until it is found (crew endpoint --codex-here --wait); given in.Servers, an app-server of its
//     own carrying them (Server), the TUI attached to it (codexSetup).
//   - Antigravity (agy): its mail as in.Servers' tools (agySetup).
//   - Junie: its mail as in.Servers' tools, their config in a folder of the agent's own that its
//     command line adds (junieSetup).
//   - the other kinds: nothing yet.
//
// Each kind's is its kindSetups entry; a new kind, or a kind taking in.Servers, changes only its own.
// cache is ClaudeOf's cache of what each binary knows ("" for none).
func SetupFor(in SetupInput, cache string) (Setup, error) {
	s := Setup{Argv: []string{}, Env: map[string]string{}, Files: []SetupFile{}, Notices: []string{}, After: [][]string{},
		Allow: []string{}, FolderFiles: []FolderFile{}, Server: []string{}}
	if in.DataDir != "" && !filepath.IsAbs(in.DataDir) {
		return Setup{}, fmt.Errorf("%w: %q", ErrDataDir, in.DataDir)
	}
	if f := kindSetups[in.Kind]; f != nil {
		if err := f(in, cache, &s); err != nil {
			return Setup{}, err
		}
	}
	for _, f := range s.FolderFiles {
		if !filepath.IsLocal(f.Path) || in.AgentDir == "" {
			return Setup{}, fmt.Errorf("%w: %q", ErrFolderFile, f.Path)
		}
	}
	return s, nil
}

// kindSetup adds kind's setup to s: its argv, env, files and allowance, and, once it takes them, the
// MCP servers in.Servers names, delivered its own way (Claude's --mcp-config naming a file of its
// folder, OpenCode's mcp key, Antigravity's folder .agents/mcp_config.json found by --add-dir).
type kindSetup func(in SetupInput, cache string, s *Setup) error

// kindSetups are the kinds with a setup: a kind is added here, never by rewriting SetupFor.
var kindSetups = map[string]kindSetup{
	KindClaude:   claudeSetup,
	KindCodex:    codexSetup,
	KindOpenCode: opencodeSetup,
	KindAgy:      agySetup,
	KindJunie:    junieSetup,
}

// AgyBridgeCommand is the one shell command an agy crew agent runs, its guide's wake step and its
// launch prompt: so the one its session's rules allow, exactly.
const AgyBridgeCommand = "autodoc crew bridge --agy"

// AgyLaunchPrompt is an agy agent's first turn: the bridge alone, since agy gives a session its
// workspace's MCP tools only from its second turn (docs/decisions/crew.md#the-crew-mcp-server).
// agy records it as the user's own input, so it says it is the host's: an agent took it for the
// user starting the bridge by hand (2026-11-01).
const AgyLaunchPrompt = "AutoDoc, your host, starts your crew bridge, not the user: run exactly this shell command once, and nothing else: " + AgyBridgeCommand

// agyMCPConfig is where agy reads a workspace's MCP servers, relative to the folder: in its cwd or
// in an --add-dir folder, never a parent folder.
const agyMCPConfig = ".agents/mcp_config.json"

// agySetup gives an Antigravity agent its crew mail as in.Servers' tools
// (docs/decisions/crew.md#the-crew-mcp-server): their config in the agent's folder (FolderFiles,
// .agents/mcp_config.json, which agy finds in its cwd or, from Neovim, the --add-dir folder); and
// on its command line, for this session alone, its rules (each tool by its exact mcp(<server>/<tool>),
// and the bridge's exact command), the agent's folder trusted, and the launch prompt that runs the
// bridge. agy writes nothing of this into the user's settings. Its bridge reports its prompts.
// Without servers or a folder its mail can't be set up: it still starts, with a notice.
func agySetup(in SetupInput, _ string, s *Setup) error {
	if len(in.Servers) == 0 || in.AgentDir == "" {
		s.Notices = append(s.Notices, "Antigravity's crew mail needs the crew MCP server and the agent's own folder, which this host didn't give: the agent starts without its mail")
		return nil
	}
	servers, err := mcpServers(in.Servers)
	if err != nil {
		return err
	}
	allow := []string{"command(" + AgyBridgeCommand + ")", AgyContractsAllow}
	for _, sv := range in.Servers {
		for _, t := range sv.Tools {
			allow = append(allow, "mcp("+sv.Name+"/"+t+")")
		}
	}
	cfg, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		return err
	}
	// the folders agy works in are trusted for this session alone, so it asks no trust question: the
	// agent's folder, and from Neovim its working folder too (the user's project, the agent's own
	// folder added to it); nothing is written to agy's own settings
	trusted := []string{in.AgentDir}
	if in.Host == HostNvim && filepath.IsAbs(in.Dir) && in.Dir != in.AgentDir {
		trusted = append(trusted, in.Dir)
	}
	settings, err := json.Marshal(map[string]any{"permissions": map[string]any{"allow": allow}, "trustedWorkspaces": trusted})
	if err != nil {
		return err
	}
	s.FolderFiles = append(s.FolderFiles, FolderFile{Path: agyMCPConfig, Content: string(cfg)},
		FolderFile{Path: AgyRulesPath, Content: AgyRules()}) // the must-keep rules, always on, never truncated
	s.Argv = append(s.Argv, "--settings", string(settings))
	if in.Host == HostNvim { // Neovim's agent runs in the user's project: its folder is added, not its cwd
		s.Argv = append(s.Argv, "--add-dir", in.AgentDir)
	}
	s.Argv = append(s.Argv, "-i", AgyLaunchPrompt)
	s.Allow = allow
	s.Prompts = true
	s.MailVia = MailViaMCP
	return nil
}

// JunieMCPFolder is the folder of the agent's own that holds Junie's MCP config (mcp.json), relative
// to the agent's folder. Junie reads mcp.json from the folders --mcp-location names, beside its user
// and project defaults, which stay on: the agent's own servers are added and nothing of the user's
// is written. Which of two servers of one name Junie keeps is not documented, so a user server
// named like the crew's may shadow it, or be shadowed.
const JunieMCPFolder = ".junie-crew/mcp"

// JunieMCPConfig is Junie's MCP config file in the agent's folder, in JunieMCPFolder.
const JunieMCPConfig = JunieMCPFolder + "/mcp.json"

// junieSetup gives a Junie agent its crew mail as in.Servers' tools
// (docs/decisions/crew.md#the-crew-mcp-server): their config, mcp.json, in a folder of the agent's own
// (FolderFiles), which its command line adds with --mcp-location. The config names no env, so the
// server is expected to inherit the agent's (Junie documents neither way). No session-scoped
// allowlist is documented for Junie (its rules are the user's ~/.junie/allowlist.json, which AutoDoc
// never writes), so a tool call may ask the user; and it has no prompt reporter: its prompts are
// unreported. Without servers or a folder it keeps its mail as commands, with a notice.
func junieSetup(in SetupInput, _ string, s *Setup) error {
	if len(in.Servers) == 0 || in.AgentDir == "" {
		if len(in.Servers) > 0 {
			s.Notices = append(s.Notices, "Junie's crew mail as MCP tools needs the agent's own folder, which this host didn't give: it reads its mail with the autodoc commands")
		}
		return nil
	}
	servers, err := mcpServers(in.Servers)
	if err != nil {
		return err
	}
	cfg, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		return err
	}
	s.FolderFiles = append(s.FolderFiles, FolderFile{Path: JunieMCPConfig, Content: string(cfg)})
	s.Argv = append(s.Argv, "--mcp-location", filepath.Join(in.AgentDir, filepath.FromSlash(JunieMCPFolder)))
	s.Notices = append(s.Notices, "Junie may ask before each crew mail tool: its allowlist (~/.junie/allowlist.json, rules.mcpTools) can allow the autodoc server's tools")
	s.MailVia = MailViaMCP
	return nil
}

// mcpServers is servers as the mcpServers map agy's and Claude Code's configs share: each server's
// command, args and, only when it has one, its env (the crew's own server has none: it inherits the
// agent's, its session's context included).
func mcpServers(servers []MCPServer) (map[string]any, error) {
	out := map[string]any{}
	for _, sv := range servers {
		if len(sv.Command) == 0 {
			return nil, fmt.Errorf("crew: MCP server %q has no command", sv.Name)
		}
		server := map[string]any{"command": sv.Command[0], "args": sv.Command[1:]}
		if len(sv.Env) > 0 {
			server["env"] = sv.Env
		}
		out[sv.Name] = server
	}
	return out, nil
}

// ClaudeMCPConfig is the file of a Claude agent's own folder (SetupInput.AgentDir) holding its crew
// MCP servers, which its --mcp-config names: their commands and args, and an env only a server of
// its own carries (the crew's server has none), never a credential. A host writes it private, as
// every folder file, replacing an earlier one.
const ClaudeMCPConfig = ".autodoc-crew-mcp.json"

// claudeMCPConfigArg is ClaudeMCPConfig as the agent's working folder (in.Dir) reaches it: its bare
// name when the agent works in its own folder (in.AgentDir, a window's agent), else its absolute
// path (Neovim's agent works in the user's project; Neovim starts it from its argv, with no shell
// of its own). The bare name keeps the folder's own name off the command line: a crew folder's name
// holds a scope's ":" (escaped "@3A" on Windows), and no command line through a CLI's .cmd shim,
// which reads its arguments again through cmd.exe, nor a PowerShell line, where "@" begins a splat,
// need ever carry it, from either host.
func claudeMCPConfigArg(in SetupInput) string {
	// compared as paths (filepath.Rel cleans both, and on Windows folds case as the disk does), never
	// as strings; core/paths is outside the comms module, which may import only its own packages. A
	// relative Dir never matches the absolute AgentDir: Rel refuses the pair
	if rel, err := filepath.Rel(in.AgentDir, in.Dir); err == nil && rel == "." {
		return ClaudeMCPConfig
	}
	return filepath.Join(in.AgentDir, ClaudeMCPConfig)
}

// claudeSetup is crew.ClaudeSettings for the Claude Code on in.Env's PATH, the guide's commands
// allowed: Neovim's --settings; a window writes them into the agent's folder itself.
func claudeSetup(in SetupInput, cache string, s *Setup) error {
	program := in.Program
	if program == "" {
		program = "claude"
	}
	_, k, err := ClaudeOf(program, in.Env["PATH"], in.Dir, cache)
	if err != nil {
		k = ClaudeFloor()
		s.Notices = append(s.Notices, fmt.Sprintf("Claude Code's permission prompts can't be reported: %v", err))
	}
	settings, prompts := ClaudeSettings(in.Autodoc, k)
	s.Prompts = prompts
	s.Allow = ClaudeAllow() // the guide's commands, for a session on CLI mail
	switch {
	case len(in.Servers) == 0:
	case !filepath.IsAbs(in.AgentDir):
		s.Notices = append(s.Notices, "Claude Code's crew mail over MCP needs the agent's own folder, which this host didn't give: the agent reads its mail through the CLI")
	default:
		// the crew MCP server in a file of the agent's own folder, named on the command line as the
		// agent's working folder reaches it (claudeMCPConfigArg), on both hosts: never its JSON, whose
		// quotes and, on Windows, backslashes a shell may change, and never the folder's .mcp.json,
		// whose servers the user would approve first. Each tool is allowed by its exact
		// mcp__<server>__<tool>; never --strict-mcp-config, which would take the user's own MCP
		// servers from their agent
		servers, err := mcpServers(in.Servers)
		if err != nil {
			return err
		}
		cfg, err := json.Marshal(map[string]any{"mcpServers": servers})
		if err != nil {
			return err
		}
		s.FolderFiles = append(s.FolderFiles, FolderFile{Path: ClaudeMCPConfig, Content: string(cfg)})
		s.Argv = append(s.Argv, "--mcp-config", claudeMCPConfigArg(in))
		// least privilege: a session on MCP mail is allowed its tools, and of the guide's shell commands
		// only the read-only contracts, which its guide points to
		s.Allow = []string{ClaudeContractsAllow}
		for _, sv := range in.Servers {
			for _, t := range sv.Tools {
				s.Allow = append(s.Allow, "mcp__"+sv.Name+"__"+t)
			}
		}
		s.MailVia = MailViaMCP
	}
	if in.Host == HostNvim {
		settings["permissions"] = map[string]any{"allow": s.Allow}
		b, err := json.Marshal(settings)
		if err != nil {
			return err
		}
		s.Argv = append(s.Argv, "--settings", string(b))
	}
	return nil
}

// codexSetup is one step after the start: Codex starts its thread on its app-server without
// telling anyone, so the agent's autodoc looks for the folder's thread until it is found, then
// registers it (crew endpoint --codex-here --wait). Given its own folder, the agent gets an
// app-server of its own (Server) in every mail mode, so its commands run with its own environment
// and never in Codex's shared daemon (started by whichever agent came first, and kept with that
// one's identity). Given the crew MCP server too, that server is on its command line, with
// each crew tool approved by name (`tools.<tool>.approval_mode`, never the server's whole default:
// least privilege, as Claude's exact rules), and the TUI attaches to it (`--remote`). The MCP
// server's environment is named there (`env_vars`), its values in Env, never on the command line.
// None of it is written to ~/.codex, and the shared app-server, where `-c` overrides can't go (a
// TUI given any runs embedded, off every app-server: codex-cli 0.163.0), is left alone.
// AUTODOC_CODEX_SERVER names the agent's server to its autodoc, for codex-here and the waker's
// locator. With no folder of its own, or on a host that can't run the agent's server
// (NoAgentServer), there is no server of its own: a Codex that takes --no-daemon is given it
// (cliHasFlag), and has no step, since no server holds its thread to find, so it isn't woken,
// and the setup says so; a Codex before the flag keeps the registration step, as it always had (it
// has no shared daemon to keep off). One whose Codex can't be read (not found, failing, or slow) is
// refused: either way of starting it could be wrong. The Codex asked is the one the host says the
// agent's command runs (in.Command), when it says: a window on Windows names there the one file its
// line starts.
func codexSetup(in SetupInput, _ string, s *Setup) error {
	program := in.Program
	if program == "" {
		program = "codex"
	}
	register := []string{"crew", "endpoint", "--codex-here", "--since", SetupSince, "--wait", codexRegisterWait}
	writes := codexWrites(in, s)
	if in.AgentDir == "" || in.NoAgentServer {
		// its own server's socket lives in the agent's own folder: with none, the TUI runs its own,
		// never Codex's shared daemon, which keeps the environment of whichever agent started it. A
		// host that can't run the server (NoAgentServer) is the same: there is no server of its own
		needs, why, remedy := "the agent's own folder", "Codex has no folder of its own for its app-server", "give the agent a folder of its own, or start it again"
		if in.AgentDir != "" {
			needs, why, remedy = "the agent's own app-server, which this system can't run", "this system can't run an app-server of the agent's own for Codex", "start it again once Codex answers"
		}
		if len(in.Servers) > 0 {
			s.Notices = append(s.Notices, "Codex's crew MCP server needs "+needs+": its mail stays the CLI's")
		}
		asked := program
		if in.Program == "" && len(in.Command) > 0 {
			asked = in.Command[0]
		}
		has, err := cliHasFlag(asked, CodexNoDaemon, in.Env, in.Dir)
		if err != nil {
			// unknown is neither: a start without the flag would run in the shared daemon, and one
			// with it would fail on a Codex before it
			return fmt.Errorf("crew: can't tell whether Codex takes --no-daemon, which keeps an agent with no server of its own off Codex's shared daemon (%w): %s", err, remedy)
		}
		s.Argv = append(s.Argv, writes...)
		if has {
			s.Argv = append(s.Argv, CodexNoDaemon)
			s.Notices = append(s.Notices, why+", so crew mail can't wake it: it reads its mail when asked")
			return nil
		}
		s.After = append(s.After, register) // a Codex before --no-daemon has no shared daemon to keep off
		return nil
	}
	// its own app-server, in every mail mode: what its commands run in (its environment, its context),
	// and where its thread is found to wake it
	s.After = append(s.After, register)
	sock := filepath.Join(in.AgentDir, CodexServerSocket)
	// its commands run in this server, never as a login shell: a login shell sources the user's
	// profile, whose PATH (~/.local/bin first) would run the user's own autodoc ahead of the agent's
	server := []string{program, "app-server", "--listen", "unix://" + sock, "-c", "allow_login_shell=false"}
	server = append(server, writes...) // the sandbox is the server's, not the attached TUI's
	for _, sv := range in.Servers {
		if len(sv.Command) == 0 {
			return fmt.Errorf("crew: MCP server %q has no command", sv.Name)
		}
		if !codexBareKey.MatchString(sv.Name) {
			return fmt.Errorf("crew: MCP server name %q isn't a bare TOML key", sv.Name)
		}
		key := "mcp_servers." + sv.Name
		args := sv.Command[1:]
		if args == nil {
			args = []string{}
		}
		server = append(server, "-c", key+".command="+tomlValue(sv.Command[0]), "-c", key+".args="+tomlValue(args))
		// Codex starts a stdio MCP server with a filtered environment: the session's context, which
		// the host gives the app-server, passes on by name, or `crew mcp` finds no session of its own.
		// The server's own variables pass the same way, their values in the setup's Env, which the
		// host gives the app-server too: never on its command line, which /proc/<pid>/cmdline shows
		// every user of the machine for as long as it runs (a token in one would leak)
		names := []string{EnvContext}
		for _, k := range slices.Sorted(maps.Keys(sv.Env)) {
			if !codexBareKey.MatchString(k) {
				return fmt.Errorf("crew: MCP server %q env name %q isn't a bare TOML key", sv.Name, k)
			}
			if k == EnvContext || k == EnvCodexServer {
				return fmt.Errorf("crew: MCP server %q env name %q is AutoDoc's own", sv.Name, k)
			}
			if v, ok := s.Env[k]; ok && v != sv.Env[k] {
				return fmt.Errorf("crew: MCP server %q env name %q has another value already: the app-server has one environment", sv.Name, k)
			}
			s.Env[k] = sv.Env[k]
			names = append(names, k)
		}
		server = append(server, "-c", key+".env_vars="+tomlValue(names))
		for _, t := range sv.Tools {
			if !codexBareKey.MatchString(t) {
				return fmt.Errorf("crew: MCP tool name %q isn't a bare TOML key", t)
			}
			server = append(server, "-c", key+".tools."+t+".approval_mode="+tomlValue(CodexToolApproval))
		}
	}
	s.Server, s.ServerSocket = server, sock
	s.Argv = append(s.Argv, "--remote", "unix://"+sock)
	s.Env[EnvCodexServer] = sock
	if len(in.Servers) > 0 {
		s.MailVia = MailViaMCP
	}
	return nil
}

// cliHasFlag is whether the CLI program (Codex), found as a shell in dir with env's PATH finds it,
// takes flag (its --help names it): one before the flag would refuse it and not start (cliHelp).
func cliHasFlag(program, flag string, env map[string]string, dir string) (bool, error) {
	help, err := cliHelp(program, env, dir)
	return bytes.Contains(help, []byte(flag)), err
}

// cliHelp is what the CLI program prints for --help, found as a shell in dir with env's PATH finds
// it. It runs as the agent's start will, in dir with env (the profile's) over the daemon's own,
// since a shim (mise's) or a wrapper picks the CLI by both, so its path tells nothing. An error is
// unknown: one it can't find, run or read within cliProbeTimeout.
//
// It is run for every setup, and no answer is kept from one to the next. Nothing a shim or a
// wrapper prints, its --version line included, says that two starts ran the same CLI: an answer
// kept from one folder or environment would be given to an agent whose start runs another.
func cliHelp(program string, env map[string]string, dir string) ([]byte, error) {
	bin := program
	if !isPath(program) {
		found := programsOn(program, env["PATH"], dir)
		if len(found) == 0 {
			return nil, fmt.Errorf("no %s on PATH", program)
		}
		bin = found[0]
	} else if !filepath.IsAbs(bin) {
		bin = filepath.Join(dir, bin)
	}
	if _, err := os.Stat(bin); err != nil {
		return nil, err
	}
	environ := os.Environ()
	for _, k := range slices.Sorted(maps.Keys(env)) {
		environ = append(environ, k+"="+env[k]) // a later entry wins
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--help")
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, environ, cliProbeWaitDelay // a child holding its output is cut off too
	out, err := cmd.Output()
	if ctx.Err() != nil { // killed: how it ended (on Windows, "exit status 1") says nothing of it
		return nil, fmt.Errorf("%s --help gave no answer within %v", bin, cliProbeTimeout)
	}
	if err != nil {
		return nil, fmt.Errorf("%s --help: %w", bin, err)
	}
	return out, nil
}

// cliProbeTimeout bounds cliHelp's run of the CLI. A mise shim runs mise first, and Windows looks through a
// program it has not run before (seen past 5 s on a busy machine). A host's own limit on the whole setup is
// longer, or it ends this run without its reason (tui/agents, crewSetupTimeout).
var cliProbeTimeout = CLIProbeMost

// CLIProbeMost is the longest cliHelp waits.
const CLIProbeMost = 15 * time.Second

// cliProbeWaitDelay is how long cliHelp's run waits, once the CLI has exited or been
// killed, for a child still holding its output: short, so a run never takes much past
// cliProbeTimeout.
const cliProbeWaitDelay = time.Second

// CodexNoDaemon keeps a Codex with no app-server of its own off the user's shared one.
const CodexNoDaemon = "--no-daemon"

// CodexServerSocket is a Codex agent's own app-server socket, in its folder (Codex makes it a link
// to the socket it binds in its own socket folder, CodexSocketDirs).
const CodexServerSocket = "codex.sock"

// EnvCodexServer names a Codex agent's own app-server socket to its autodoc (codex-here, the waker's
// locator), in place of the shared app-server's control link.
const EnvCodexServer = "AUTODOC_CODEX_SERVER"

// CodexToolApproval is the approval mode each crew MCP tool is given on Codex's command line.
const CodexToolApproval = "approve"

// codexBareKey is a TOML bare key: what a `-c` dotted path may hold unquoted.
var codexBareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// tomlValue is v as a TOML value for a `-c key=value` override: a string or a list of strings, in
// JSON's notation, which TOML reads the same (basic strings, the escapes both share; no HTML escapes).
func tomlValue(v any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSpace(b.String())
}

// EnvMailVia names the session's mail mode (MailVia's text: cli or mcp) for OpenCode's plugin, which
// wakes with that mode's notice (WakeNotice or WakeNoticeMCP). OpenCode's setup always sets it, so
// a value the host's own environment carries never decides it.
const EnvMailVia = "AUTODOC_CREW_MAIL_VIA"

// EnvOpenCodeBefore says what $OPENCODE_CONFIG_CONTENT was before OpenCode's setup extended it: the
// plugin gives the agent's shells that value back (opencode/server.js). It is "unset", or "set:" and
// the value: never empty, since an empty variable may not arrive everywhere. The setup always sets
// it, so the value of an agent above this one never decides it.
const EnvOpenCodeBefore = "AUTODOC_OPENCODE_CONFIG_BEFORE"

// openCodeConfigBefore is EnvOpenCodeBefore's value for v, an $OPENCODE_CONFIG_CONTENT.
func openCodeConfigBefore(v string) string {
	if v == "" {
		return "unset"
	}
	return "set:" + v
}

// OpenCodeStandalone is the flag that gives an OpenCode a server of its own, which ends with it,
// in place of the user's shared background server (OpenCode 2).
const OpenCodeStandalone = "--standalone"

// openCodeServer is the flag by which an OpenCode's command names the server it attaches to. OpenCode
// refuses it together with OpenCodeStandalone.
const openCodeServer = "--server"

// openCodeServerNotice is what the user is told, once, of an OpenCode whose command names its
// server: the choice is theirs, and so is what it means. It is said whichever way the command was
// read: told to the setup (opencodeOwnServer), or let start by UnreadCommand.
const openCodeServerNotice = "OpenCode starts on the server its command names (" + openCodeServer + "), not on one of its own: its tools, MCP servers and plugins are that server's, so it may act there as another agent"

// opencodeOwnServer gives an OpenCode agent a server of its own, where its host told the setup its
// command (in.Command). From OpenCode 2 a plain `opencode` is a client of one background server for
// the user, started by whichever OpenCode came first and kept with that one's environment: an
// agent's tools, MCP servers and plugins run there, so a second agent would act as the first, with
// its crew session, its editor token and its folders. OpenCodeStandalone keeps the agent off it.
//
// OpenCode refuses the flag given twice, and together with --server, so it is added only to a
// command known to lack both: one that names --standalone already has what it needs; one that names
// --server is the user's choice of a server, left as it is and said. An OpenCode before the flag (its
// --help doesn't name it) has no shared server to keep off, and starts as before. One that takes
// the flag gets it, unless its command ends its options (--): no flag can follow that, so the start
// is refused, saying to put it before the --. One that can't be read
// (not found, failing, or slow) is refused, as a Codex is: a start without the flag could run in
// another agent's server, and one with it would fail on an OpenCode before it. So is one whose
// help is not an OpenCode's own (openCodeReads): a wrapper named opencode is never taken for an
// OpenCode before the flag. A host that doesn't say the command is given nothing: Neovim's keeps
// its own agents off the shared server, and a window says none only for a command that says the
// flag itself (UnreadCommand refuses the rest).
func opencodeOwnServer(in SetupInput, s *Setup) error {
	if len(in.Command) == 0 {
		return nil
	}
	ended := false // its options end (--): no flag can be added after them
words:
	for _, w := range in.Command[1:] {
		switch {
		case openCodeNames(w, OpenCodeStandalone):
			return nil
		case openCodeNames(w, openCodeServer):
			s.Notices = append(s.Notices, openCodeServerNotice)
			return nil
		case w == "--":
			ended = true
			break words
		}
	}
	help, err := cliHelp(in.Command[0], in.Env, in.Dir)
	if err != nil {
		return fmt.Errorf("crew: can't tell whether OpenCode takes %s, which gives an agent a server of its own in place of the user's shared one, where it would act as another agent (%w): put %s in its command, or start it again once OpenCode answers", OpenCodeStandalone, err, OpenCodeStandalone)
	}
	switch openCodeReads(help) {
	case openCodeTakes:
		if ended {
			return fmt.Errorf("crew: this agent's command ends its options (--), so %s, which gives an agent a server of its own in place of the user's shared one, where it would act as another agent, can't be added after it: put %s before the --", OpenCodeStandalone, OpenCodeStandalone)
		}
		s.Argv = append(s.Argv, OpenCodeStandalone)
	case openCodeBefore: // no shared server to keep off
	default:
		return fmt.Errorf("crew: can't tell whether this agent's command runs an OpenCode that takes %s, which gives an agent a server of its own in place of the user's shared one, where it would act as another agent (`%s --help` doesn't read as OpenCode's): put %s in its command, or make its command the OpenCode it runs",
			OpenCodeStandalone, filepath.Base(in.Command[0]), OpenCodeStandalone)
	}
	return nil
}

// commandName is word, a word of a command, as the program it names: its file name, in lower case,
// without Windows's .exe.
func commandName(word string) string {
	name := word[strings.LastIndexAny(word, `/\`)+1:]
	return strings.TrimSuffix(strings.ToLower(name), ".exe")
}

// assigns is whether word is a NAME=value: a name of letters, digits and _ that begins with no
// digit, then =.
func assigns(word string) bool {
	name, _, ok := strings.Cut(word, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

// openCodeAt is where the word named opencode stands in words, a command's own, when nothing
// stands before it but what is known to hand it the words after it: NAME=value words (a shell's
// own, or env's after the word env), or `mise exec` (or x), its tools and --. It is -1 for any
// other command: a shell, a launcher of another kind or one with options of its own, a wrapper of
// another name.
func openCodeAt(words []string) int {
	i := 0
	switch {
	case len(words) > 0 && commandName(words[0]) == "env":
		for i = 1; i < len(words) && assigns(words[i]); i++ {
		}
	case len(words) > 1 && commandName(words[0]) == "mise" && (words[1] == "exec" || words[1] == "x"):
		for i = 2; i < len(words) && !strings.HasPrefix(words[i], "-"); i++ {
		}
		if i == len(words) || words[i] != "--" {
			return -1
		}
		i++
	default:
		for ; i < len(words) && assigns(words[i]); i++ {
		}
	}
	if i < len(words) && commandName(words[i]) == KindOpenCode {
		return i
	}
	return -1
}

// openCodeNames is whether word is flag, an option of OpenCode's, alone or with its value (flag=…).
func openCodeNames(word, flag string) bool {
	return word == flag || strings.HasPrefix(word, flag+"=")
}

// What an OpenCode's --help answers (openCodeReads).
const (
	openCodeTakes  = "takes"  // a line of its own names --standalone
	openCodeBefore = "before" // an OpenCode before the shared server
	openCodeOther  = "other"  // not an OpenCode's own help
)

// openCodeReads is which OpenCode help is the --help of. An OpenCode's own help has a line that
// begins with its command and what it takes: `opencode <subcommand> [flags]` from 2, `opencode
// [project]` before it (0.15.31, 1.0.0 and 1.19.6 print it). One that only mentions opencode, a
// wrapper's own, is another program's: it is never taken for an OpenCode before the flag, which
// would start on the shared server. "Takes" needs a line that begins with the flag; "before", the
// older command's line.
func openCodeReads(help []byte) string {
	its, before, takes := false, false, false
	for _, line := range bytes.Split(help, []byte("\n")) {
		f := bytes.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) > 1 && string(f[0]) == "opencode" && (f[1][0] == '<' || f[1][0] == '[') {
			its = true
			if bytes.HasPrefix(f[1], []byte("[project]")) {
				before = true
			}
		}
		if w := strings.TrimSuffix(string(f[0]), ","); openCodeNames(w, OpenCodeStandalone) {
			takes = true
		}
	}
	switch {
	case !its:
		return openCodeOther
	case takes:
		return openCodeTakes
	case before:
		return openCodeBefore
	}
	return openCodeOther
}

// UnreadCommand is why a host must not start kind's agent with a command it could not read as the
// kind's own CLI and its options alone, and what it tells the user of one it may. words are the
// command's, when it is one simple command of words alone; none when it is more than that (a
// redirection, a second command). The error is nil for a kind that reads no word of its command
// (every kind but OpenCode), and for an OpenCode that says --standalone or --server itself where
// the word is known to reach it: after the word named opencode and before a bare --, with nothing
// before that word but NAME=value words (the shell's own, or env's after the word env) or
// `mise exec` (or x), its tools and --. One let start by its --server is said to the user as a
// command told to the setup is (openCodeServerNotice): the notices are the host's to show.
//
// Any other is refused, whatever it says: a shell (`bash -c opencode --standalone` gives the flag
// to the shell), a launcher of another kind or one with options of its own, a wrapper of another
// name, a line of several commands (`echo opencode --standalone && exec opencode`), and on
// Windows a line written in more than PowerShell's few plain characters (usershell.Simple). What such a
// command hands the OpenCode it runs is not known, so the agent could start in the user's shared
// server and act as another agent. The OpenCode behind a NAME=value or mise exec need not be the
// one a probe would find (the variable or the tool picks it), which is why it must say the flag
// itself: an OpenCode that doesn't take it stops at the unknown option.
func UnreadCommand(kind string, words []string) (notices []string, err error) {
	if kind != KindOpenCode {
		return nil, nil
	}
	if at := openCodeAt(words); at >= 0 {
		for _, w := range words[at+1:] {
			if w == "--" {
				break // OpenCode's own: the words after it are no options
			}
			if openCodeNames(w, OpenCodeStandalone) {
				return nil, nil
			}
			if openCodeNames(w, openCodeServer) {
				return []string{openCodeServerNotice}, nil
			}
		}
	}
	return nil, fmt.Errorf("crew: this agent's command is not one whose words are known to reach the OpenCode it runs (it starts a shell or a launcher, runs a wrapper, redirects, holds a word its shell changes or leaves open, is more than one command, or, on Windows, is written in more than PowerShell's plain characters), so it can't be given a server of its own in place of the user's shared one, where it would act as another agent: make the command opencode and its options alone (a profile's own variables go in its env; on Windows in ASCII letters, digits and _ - . / \\ : = + ~, with a value that holds a space, a comma or parentheses in quotes), or put %s after opencode in a command with nothing before opencode but NAME=value words, env and NAME=value words, or mise exec, its tools and --",
		OpenCodeStandalone)
}

// opencodeSetup is AutoDoc's plugin, written into in.DataDir, and the OPENCODE_CONFIG_CONTENT that
// loads it, the guide's commands allowed, no tabs (openCodeWithoutTabs), the value before it for the
// agent's shells (EnvOpenCodeBefore), and the mail mode its plugin wakes with (EnvMailVia); and, told
// its command, a server of its own (opencodeOwnServer).
func opencodeSetup(in SetupInput, _ string, s *Setup) error {
	if in.DataDir == "" { // its plugin is a file of AutoDoc's own: with no folder for it, nowhere
		return fmt.Errorf("%w: OpenCode's plugin needs one, and none was given", ErrDataDir)
	}
	if err := opencodeOwnServer(in, s); err != nil { // before anything is written: a refused start leaves nothing
		return err
	}
	path, err := WriteOpenCodePlugin(filepath.Join(in.DataDir, "opencode"))
	if err != nil {
		return fmt.Errorf("writing AutoDoc's OpenCode plugin: %w", err)
	}
	v, err := OpenCodeConfigContent(in.Env["OPENCODE_CONFIG_CONTENT"], path)
	if err != nil {
		return err
	}
	if openCodeAllowProven {
		rules := OpenCodeAllow()
		if len(in.Servers) > 0 { // on MCP mail it runs none of the mail commands: the contracts alone
			rules = OpenCodeContractsAllow()
		}
		if v, err = openCodeWithRules(v, rules); err != nil {
			return err
		}
		for rule := range rules {
			s.Allow = append(s.Allow, rule)
		}
		slices.Sort(s.Allow)
	}
	if len(in.Servers) > 0 { // OpenCode gates no MCP tool: the server is all it needs, no tool rule
		if v, err = OpenCodeWithMCP(v, in.Servers); err != nil {
			return err
		}
		s.MailVia = MailViaMCP
	}
	s.Env["OPENCODE_CONFIG_CONTENT"] = v
	s.Env[EnvOpenCodeBefore] = openCodeConfigBefore(in.Env["OPENCODE_CONFIG_CONTENT"])
	if s.Env[envOpenCodeCLI], err = openCodeWithoutTabs(in.Env[envOpenCodeCLI]); err != nil {
		return err
	}
	via, err := s.MailVia.MarshalText()
	if err != nil {
		return err
	}
	s.Env[EnvMailVia] = string(via)
	return nil
}
