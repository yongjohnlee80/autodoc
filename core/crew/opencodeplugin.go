package crew

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/yongjohnlee80/golib/paths"
)

// AutoDoc's OpenCode plugin (docs/decisions/crew.md#wakers-and-the-wake-scheduler) registers its
// session and wakes it when asked (crew.OpenCodeWaker). It is a folder of four files, for the two
// plugin shapes OpenCode has had: OpenCode 1 imports the folder's index.js, into the agent's own
// opencode process; OpenCode 2 loads its tui.js into the agent's TUI and its server.js into its
// server, and never index.js. Each is one side of crew.js, the waker itself.

//go:embed opencode/crew.js
var opencodePluginCore []byte

//go:embed opencode/autodoc-crew.js
var opencodePluginV1 []byte

//go:embed opencode/server.js
var opencodePluginServer []byte

//go:embed opencode/tui.js
var opencodePluginTUI []byte

// opencodePluginFile is one file of the plugin's folder.
type opencodePluginFile struct {
	name string
	body []byte
}

// opencodePluginFiles are the plugin's files, as its folder holds them.
var opencodePluginFiles = []opencodePluginFile{
	{"crew.js", opencodePluginCore},
	{"index.js", opencodePluginV1},
	{"server.js", opencodePluginServer},
	{"tui.js", opencodePluginTUI},
}

// opencodePluginStem starts the name of every plugin folder AutoDoc writes. opencodePluginOld is the
// single file an AutoDoc before the folder wrote, which OpenCode 2 loads nothing from.
const (
	opencodePluginStem = "autodoc-crew-"
	opencodePluginOld  = "autodoc-crew.js"
)

// opencodePluginFolder is a plugin folder's name: the stem and a digest.
var opencodePluginFolder = regexp.MustCompile(`^` + regexp.QuoteMeta(opencodePluginStem) + `[0-9a-f]{12}$`)

// OpenCodePluginName is the plugin's folder name in AutoDoc's opencode folder. It ends in a digest
// of the folder's files, so a folder is written once and never changed: another AutoDoc's plugin is
// another folder, neither writes over the other's, and OpenCode, which loads a changed plugin
// again, never sees this one change under an agent that runs.
var OpenCodePluginName = opencodePluginStem + opencodePluginDigest(opencodePluginFiles)

// opencodePluginDigest is the digest in the name of a folder holding files: of each file's name,
// length and bytes.
func opencodePluginDigest(files []opencodePluginFile) string {
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%s %d\n", f.name, len(f.body))
		h.Write(f.body)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// opencodePluginWhole is whether the folder at path holds every file of the plugin as it is.
func opencodePluginWhole(path string) bool {
	for _, f := range opencodePluginFiles {
		if b, err := os.ReadFile(filepath.Join(path, f.name)); err != nil || !bytes.Equal(b, f.body) {
			return false
		}
	}
	return true
}

// WriteOpenCodePlugin writes the plugin's folder into dir, unless it is there already as it is, and
// answers the folder's path. The folder is made beside its place and renamed into it: an opencode
// starting at the moment finds no folder, or a whole one.
func WriteOpenCodePlugin(dir string) (string, error) {
	path := filepath.Join(dir, OpenCodePluginName)
	if opencodePluginWhole(path) {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(dir, "."+OpenCodePluginName+".*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }() // after the rename, nothing is there: a no-op
	for _, f := range opencodePluginFiles {
		file := filepath.Join(tmp, f.name)
		if err := os.WriteFile(file, f.body, 0o644); err != nil {
			return "", err
		}
		if err := os.Chmod(file, 0o644); err != nil { // whatever the umask: opencode reads it
			return "", err
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err == nil {
		return path, nil
	}
	// A folder is in its place. Another AutoDoc of this build made it meanwhile, whole: done. Or one
	// is there that is not whole (a file of it changed, or went missing): each such file is put
	// right, renamed over its own.
	if opencodePluginWhole(path) {
		return path, nil
	}
	for _, f := range opencodePluginFiles {
		if b, err := os.ReadFile(filepath.Join(path, f.name)); err == nil && bytes.Equal(b, f.body) {
			continue
		}
		if err := os.Rename(filepath.Join(tmp, f.name), filepath.Join(path, f.name)); err != nil {
			return "", err
		}
	}
	return path, nil
}

// pluginURL is the file URL of the plugin at path: absolute, and escaped, so a folder whose name
// holds '#', '?', '%', a space or any non-ASCII names the very folder (a URL's '#' starts a fragment
// and '%' an escape).
func pluginURL(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return paths.URL(paths.OS(abs)) // file:///C:/x on Windows: a bare C:/x path would read as a host
}

// OpenCodeWithAllow is content (an OPENCODE_CONFIG_CONTENT) with the guide's commands allowed
// (OpenCodeAllow) in its permission.bash, every rule already there kept: a session's own config,
// never the user's opencode.json. A bash that is one action for every command ("ask") stays that
// action for the rest ("*"); a permission that is no object is left as it is, with no allowance.
func OpenCodeWithAllow(content string) (string, error) {
	return openCodeWithRules(content, OpenCodeAllow())
}

// openCodeWithRules is OpenCodeWithAllow with rules in place of the guide's commands.
func openCodeWithRules(content string, rules map[string]any) (string, error) {
	cfg := map[string]any{}
	d := json.NewDecoder(bytes.NewReader([]byte(content)))
	d.UseNumber()
	if err := d.Decode(&cfg); err != nil || cfg == nil {
		return "", fmt.Errorf("OPENCODE_CONFIG_CONTENT is not a JSON object: %v", err)
	}
	perm, ok := cfg["permission"].(map[string]any)
	if !ok && cfg["permission"] != nil {
		return content, nil // not a shape to add rules to: the agent's own, untouched
	}
	if perm == nil {
		perm = map[string]any{}
	}
	bash, ok := perm["bash"].(map[string]any)
	if action, isAction := perm["bash"].(string); isAction {
		bash, ok = map[string]any{"*": action}, true
	}
	if !ok && perm["bash"] != nil {
		return content, nil // not a shape to add rules to: the agent's own, untouched
	}
	if bash == nil {
		bash = map[string]any{}
	}
	for rule, v := range rules {
		bash[rule] = v
	}
	perm["bash"], cfg["permission"] = bash, perm
	return encodeOpenCodeConfig(cfg)
}

// encodeOpenCodeConfig is cfg as OPENCODE_CONFIG_CONTENT: one line, its strings as written ('<',
// '>' and '&' unescaped).
func encodeOpenCodeConfig(cfg map[string]any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(cfg); err != nil {
		return "", err
	}
	return string(bytes.TrimSuffix(b.Bytes(), []byte("\n"))), nil
}

// setOpenCodeConfig reads value, set in the environment variable name: one JSON object and nothing after
// it, or nothing at all. The refusal doesn't show it.
func setOpenCodeConfig(name, value string) (map[string]any, error) {
	cfg := map[string]any{}
	if value == "" {
		return cfg, nil
	}
	d := json.NewDecoder(strings.NewReader(value))
	d.UseNumber()
	if err := d.Decode(&cfg); err != nil || cfg == nil {
		return nil, fmt.Errorf("$%s is set and is not a JSON object: %v", name, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("$%s is set and has more after its JSON object", name)
	}
	return cfg, nil
}

// envOpenCodeCLI holds settings for one start of OpenCode 2's TUI, which it merges over the user's own
// cli.json key by key. An OpenCode 1 reads neither.
const envOpenCodeCLI = "OPENCODE_CLI_CONFIG_CONTENT"

// openCodeWithoutTabs is $OPENCODE_CLI_CONFIG_CONTENT, existing kept whole but for its tabs' mode,
// which is off. OpenCode 2 keeps the tabs' list by folder and not by agent: two agents in one folder
// would share it, and one could go on with the other's conversation.
//
// Decision: docs/decisions/crew.md#an-opencode-agent-has-no-tabs
func openCodeWithoutTabs(existing string) (string, error) {
	cfg, err := setOpenCodeConfig(envOpenCodeCLI, existing)
	if err != nil {
		return "", err
	}
	tabs, ok := cfg["tabs"].(map[string]any)
	if cfg["tabs"] != nil && !ok {
		return "", fmt.Errorf("$%s's tabs is not an object", envOpenCodeCLI)
	}
	if tabs == nil {
		tabs = map[string]any{}
	}
	tabs["mode"] = "off"
	cfg["tabs"] = tabs
	return encodeOpenCodeConfig(cfg)
}

// OpenCodeWithMCP is OPENCODE_CONFIG_CONTENT v with servers in its mcp key, each a local server
// (its command and args as one list, its env, enabled): the user's own MCP servers are kept, and one
// of the same name is AutoDoc's.
func OpenCodeWithMCP(v string, servers []MCPServer) (string, error) {
	cfg := map[string]any{}
	d := json.NewDecoder(strings.NewReader(v))
	d.UseNumber()
	if err := d.Decode(&cfg); err != nil || cfg == nil {
		return "", fmt.Errorf("OPENCODE_CONFIG_CONTENT is not a JSON object: %v", err)
	}
	mcp, ok := cfg["mcp"].(map[string]any)
	if cfg["mcp"] != nil && !ok {
		return "", errors.New("OPENCODE_CONFIG_CONTENT's mcp is not an object")
	}
	if mcp == nil {
		mcp = map[string]any{}
	}
	for _, sv := range servers {
		if len(sv.Command) == 0 {
			return "", fmt.Errorf("crew: MCP server %q has no command", sv.Name)
		}
		server := map[string]any{"type": "local", "command": slices.Clone(sv.Command), "enabled": true}
		if len(sv.Env) > 0 {
			server["environment"] = sv.Env
		}
		mcp[sv.Name] = server
	}
	cfg["mcp"] = mcp
	return encodeOpenCodeConfig(cfg)
}

// OpenCodeConfigContent is $OPENCODE_CONFIG_CONTENT with the plugin's folder at path in its plugin
// list: existing, a value already set (the user's, or another tool's), kept whole and its list
// extended, never replaced. OpenCode merges it over the user's own configuration.
//
// The list is the key `plugin`, with the folder as a file URL, which is the one entry both
// OpenCodes load: OpenCode 1 imports a folder's index.js, and OpenCode 2 still reads this key and
// takes the folder's parts (read on 1.0.0, 1.18.29, 1.19.6 and 2.5.1). OpenCode 2's own key,
// `plugins`, is not written: nothing says every OpenCode 1 lets a key it does not know pass, and one
// that refused it would not start, where an OpenCode 2 that stops reading `plugin` only loses the
// wake, and says so in crew.list.
//
// An AutoDoc plugin the list already names (openCodePluginEntry) gives way to this one: a process
// holds one waker. A plugin whose path holds a '?' is refused: opencode loads none from there, its
// URL escaped or not (by a live probe).
func OpenCodeConfigContent(existing, path string) (string, error) {
	if strings.ContainsRune(path, '?') {
		return "", fmt.Errorf("the plugin's folder %s holds a '?', and opencode loads no plugin from such a path: give --dir another folder", filepath.Dir(path))
	}
	cfg, err := setOpenCodeConfig("OPENCODE_CONFIG_CONTENT", existing)
	if err != nil {
		return "", err
	}
	u, err := pluginURL(path)
	if err != nil {
		return "", err
	}
	var list []any
	switch p := cfg["plugin"].(type) {
	case nil:
	case []any:
		list = p
	default:
		return "", errors.New("$OPENCODE_CONFIG_CONTENT's plugin is not a list")
	}
	list = slices.DeleteFunc(list, func(e any) bool {
		s, ok := e.(string)
		return ok && s != u && openCodePluginEntry(s)
	})
	if !slices.Contains(list, any(u)) {
		list = append(list, u)
	}
	cfg["plugin"] = list
	return encodeOpenCodeConfig(cfg)
}

// openCodePluginEntry is whether entry, one of a plugin list, names an AutoDoc crew plugin by its
// last element: a plugin folder (this build's or another's), or the single file an AutoDoc before
// the folder wrote. It may be a file URL or a path.
func openCodePluginEntry(entry string) bool {
	e := strings.TrimRight(strings.ReplaceAll(entry, `\`, "/"), "/")
	base := e[strings.LastIndexByte(e, '/')+1:]
	return base == opencodePluginOld || opencodePluginFolder.MatchString(base)
}
