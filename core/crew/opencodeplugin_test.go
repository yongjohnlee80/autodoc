//go:build unix

package crew

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// pluginSources are the plugin's files by their name in its folder, as text.
func pluginSources() map[string]string {
	m := map[string]string{}
	for _, f := range opencodePluginFiles {
		m[f.name] = string(f.body)
	}
	return m
}

// TestThePluginWakesWithTheFixedNoticeAlone: the plugin's notices are WakeNotice and
// WakeNoticeMCP, and it wakes with the one its session's mail mode names (EnvMailVia mcp: the MCP
// one; anything else: the CLI's); it never reads text from a request (a stray connection of the user's can do no more
// than a spurious wake), bounds the request, acts on a whole line alone, refuses a session not its
// own, keeps its socket in a folder only the user can reach, and never types into the TUI. The waker
// (crew.js) starts a turn in one place, with the notice, and each OpenCode's side of it passes on
// the text it is given and no other.
func TestThePluginWakesWithTheFixedNoticeAlone(t *testing.T) {
	t.Parallel()
	files := pluginSources()
	core := files["crew.js"]
	notice, _ := json.Marshal(WakeNotice)
	noticeMCP, _ := json.Marshal(WakeNoticeMCP)
	for what, want := range map[string]string{
		"the notice is WakeNotice":               "const NOTICE = " + string(notice) + ";",
		"the MCP notice is WakeNoticeMCP":        "const NOTICE_MCP = " + string(noticeMCP) + ";",
		"the mail mode picks it":                 "const notice = process.env." + EnvMailVia + ` === "mcp" ? NOTICE_MCP : NOTICE;`,
		"it wakes with that notice":              "return host.prompt(id, notice);",
		"where, its own session decides":         "choose(session)\n          .then((id) => {",
		"the request is bounded":                 "if (s.data.buf.length > MAX_REQUEST) {",
		"only a whole line is acted on":          `if (nl < 0) return;`,
		"another session is refused":             `if (!session || req?.session !== session) return reply(s, { ok: false, refused:`,
		"its folder is made 0700":                "mkdirSync(dir, { mode: 0o700 })",
		"a folder others can reach is refused":   "(st.mode & 0o077) !== 0",
		"inert outside a crew session":           "if (!process.env.AUTODOC_CREW_CONTEXT) return null;",
		"inert under the session's own opencode": "if (holder && holder !== process.pid && alive(holder)) return null;",
	} {
		if !strings.Contains(core, want) {
			t.Errorf("%s: the waker lacks %q", what, want)
		}
	}
	if n := strings.Count(core, "host.prompt("); n != 1 {
		t.Errorf("the waker starts a turn in %d places, want the notice's alone", n)
	}
	// each side starts the turn the waker asks for, with the text it is handed
	for name, side := range map[string]struct{ call, with string }{
		"index.js": {"promptAsync(", `body: { parts: [{ type: "text", text }]`},
		"tui.js":   {"session.prompt(", `client.session.prompt({ sessionID: id, text })`},
	} {
		if n := strings.Count(files[name], side.call); n != 1 || !strings.Contains(files[name], side.with) {
			t.Errorf("%s starts a turn in %d places (%s), want one, as %q", name, n, side.call, side.with)
		}
	}
	for name, src := range files {
		if n := strings.Count(src, "text: "); n != 0 {
			t.Errorf("%s names a text of its own in %d places, want none: the notice is the waker's", name, n)
		}
		if m := regexp.MustCompile(`req(\?)?\.(notice|text|message|content|parts)`).FindString(src); m != "" {
			t.Errorf("%s reads %s from a request", name, m)
		}
		// the TUI is asked to show a session, never typed into
		for _, typing := range []string{"appendPrompt", "submitPrompt", "append-prompt", "submit-prompt", "tui.prompt.append", "tui.command.execute", "prompt.submit", "keymap"} {
			if strings.Contains(src, typing) {
				t.Errorf("%s types into the TUI (%s)", name, typing)
			}
		}
	}
	// OpenCode 1: select-session is the one route of the TUI's it calls
	if routes := regexp.MustCompile(`/tui/[a-z/-]+`).FindAllString(files["index.js"], -1); len(slices.DeleteFunc(routes, func(r string) bool { return r == "/tui/select-session" })) > 0 {
		t.Errorf("index.js calls the TUI's %v, beyond select-session", routes)
	}
	// OpenCode 2: the router is asked for a session's screen, and nothing else
	if all, show := strings.Count(files["tui.js"], "router.navigate("), strings.Count(files["tui.js"], `router.navigate({ type: "session", sessionID: id })`); all != 1 || show != 1 {
		t.Errorf("tui.js moves the TUI in %d places, %d of them to a session's screen: want one, that one", all, show)
	}
}

// TestThePluginIsWrittenWhole: the plugin's folder is written into AutoDoc's as embedded, readable
// by opencode, under a name that ends in its files' digest; an unchanged one is left as it is (not
// written again); one that is not whole (a file changed, another missing) is put right; and another
// AutoDoc's folder beside it is left alone.
func TestThePluginIsWrittenWhole(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "opencode")
	path, err := WriteOpenCodePlugin(dir)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != OpenCodePluginName || !opencodePluginFolder.MatchString(OpenCodePluginName) {
		t.Errorf("the plugin's folder is %s, want %s, a stem and a digest", filepath.Base(path), OpenCodePluginName)
	}
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o755 {
		t.Fatalf("the plugin's folder: %v %v", fi, err)
	}
	var names []string
	es, _ := os.ReadDir(path)
	for _, e := range es {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"crew.js", "index.js", "server.js", "tui.js"}) {
		t.Errorf("the folder holds %v", names)
	}
	for _, f := range opencodePluginFiles {
		b, err := os.ReadFile(filepath.Join(path, f.name))
		fi, _ := os.Stat(filepath.Join(path, f.name))
		if err != nil || !bytes.Equal(b, f.body) || len(b) == 0 || fi.Mode().Perm() != 0o644 {
			t.Errorf("%s: %v, as embedded %v, %d bytes, %v", f.name, err, bytes.Equal(b, f.body), len(b), fi.Mode().Perm())
		}
	}
	before, _ := os.Stat(filepath.Join(path, "tui.js"))
	if _, err := WriteOpenCodePlugin(dir); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(filepath.Join(path, "tui.js")); !os.SameFile(before, after) {
		t.Error("an unchanged plugin was written again")
	}
	for what, harm := range map[string]func() error{
		"a file changed": func() error { return os.WriteFile(filepath.Join(path, "index.js"), []byte("// changed\n"), 0o644) },
		"a file missing": func() error { return os.Remove(filepath.Join(path, "crew.js")) },
	} {
		if err := harm(); err != nil {
			t.Fatal(err)
		}
		if got, err := WriteOpenCodePlugin(dir); err != nil || got != path {
			t.Errorf("%s: %s %v", what, got, err)
		}
		for _, f := range opencodePluginFiles { // read here, not through the code's own check
			if b, err := os.ReadFile(filepath.Join(path, f.name)); err != nil || !bytes.Equal(b, f.body) {
				t.Errorf("%s: %s is not put right (%v)", what, f.name, err)
			}
		}
		if es, _ := os.ReadDir(dir); len(es) != 1 {
			t.Errorf("%s: AutoDoc's folder holds %d entries, want the plugin's folder alone (no temporary left)", what, len(es))
		}
	}
	if after, _ := os.Stat(filepath.Join(path, "tui.js")); !os.SameFile(before, after) {
		t.Error("a file that was as it should be was written again")
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Errorf("AutoDoc's folder holds %d entries, want the plugin's folder alone (no temporary left)", len(es))
	}
	other := filepath.Join(dir, opencodePluginStem+"000000000000")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "index.js"), []byte("// another AutoDoc's\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteOpenCodePlugin(dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(other, "index.js")); string(b) != "// another AutoDoc's\n" {
		t.Error("another AutoDoc's folder was written over")
	}
	if es, _ := os.ReadDir(dir); len(es) != 2 {
		t.Errorf("AutoDoc's folder holds %d entries, want the two plugin folders", len(es))
	}
}

// TestThePluginsFolderIsNamedByItsFiles: the digest in the folder's name is of its files, so a
// change to any of them, or to which name holds which bytes, is another folder.
func TestThePluginsFolderIsNamedByItsFiles(t *testing.T) {
	t.Parallel()
	f := opencodePluginFiles
	was := opencodePluginDigest(f)
	if OpenCodePluginName != opencodePluginStem+was {
		t.Fatalf("the folder is %s, its files' digest %s", OpenCodePluginName, was)
	}
	last := len(f[0].body) - 1
	seen := map[string]string{was: "as embedded"}
	for what, files := range map[string][]opencodePluginFile{
		"a byte more in one file":   {{f[0].name, append(slices.Clone(f[0].body), ' ')}, f[1], f[2], f[3]},
		"two files' bytes swapped":  {{f[0].name, f[1].body}, {f[1].name, f[0].body}, f[2], f[3]},
		"a file fewer":              {f[0], f[1], f[2]},
		"a file under another name": {{"waker.js", f[0].body}, f[1], f[2], f[3]},
		"a byte moved to the next":  {{f[0].name, f[0].body[:last]}, {f[1].name, append(slices.Clone(f[0].body[last:]), f[1].body...)}, f[2], f[3]},
	} {
		d := opencodePluginDigest(files)
		if other, dup := seen[d]; dup {
			t.Errorf("%s has the digest of %s", what, other)
		}
		seen[d] = what
	}
}

// TestTheOpenCodeConfigExtendsWhatIsSet: OPENCODE_CONFIG_CONTENT gets the plugin's folder in its
// plugin list, and no other key; a value already set is kept whole, its list extended (never
// replaced, nor the plugin listed twice); an AutoDoc plugin it already names gives way to this
// one, wherever it is, while what only resembles one stays; and a value that is no JSON object, or
// whose plugin is no list, is refused.
func TestTheOpenCodeConfigExtendsWhatIsSet(t *testing.T) {
	t.Parallel()
	p := "/d/" + OpenCodePluginName
	u := `"file:///d/` + OpenCodePluginName + `"`
	for in, want := range map[string]string{
		"": `{"plugin":[` + u + `]}`,
		`{"theme":"x","plugin":["file:///u.js"]}`: `{"plugin":["file:///u.js",` + u + `],"theme":"x"}`,
		`{"plugin":[` + u + `]}`:                  `{"plugin":[` + u + `]}`,
		`{"plugin":[` + u + `,"file:///u.js"]}`:   `{"plugin":[` + u + `,"file:///u.js"]}`, // where it was, not moved
		`{"n":12345678901234567890,"plugin":[]}`:  `{"n":12345678901234567890,"plugin":[` + u + `]}`,
		`{"agent":{"a":{"prompt":"<&>"}}}`:        `{"agent":{"a":{"prompt":"<&>"}},"plugin":[` + u + `]}`,
		`{"plugin":[{"package":"x"}]}`:            `{"plugin":[{"package":"x"},` + u + `]}`,
		// the single file of an AutoDoc before the folder, and another AutoDoc's folder, as a URL or a path
		`{"plugin":["file:///old/opencode/autodoc-crew.js","file:///u.js","/other/autodoc-crew-0123456789ab","file:///x/autodoc-crew-0123456789ab/","C:\\x\\autodoc-crew.js"]}`: `{"plugin":["file:///u.js",` + u + `]}`,
		// what only resembles one
		`{"plugin":["file:///u/autodoc-crew-notadigest00","file:///u/my-autodoc-crew.js","file:///u/autodoc-crew.js.bak","file:///u/autodoc-crew-0123456789abc"]}`: `{"plugin":["file:///u/autodoc-crew-notadigest00","file:///u/my-autodoc-crew.js","file:///u/autodoc-crew.js.bak","file:///u/autodoc-crew-0123456789abc",` + u + `]}`,
	} {
		if got, err := OpenCodeConfigContent(in, p); err != nil || got != want {
			t.Errorf("%q: %s %v, want %s", in, got, err, want)
		}
	}
	for _, bad := range []string{"null", "[]", "{", `{"plugin":"file:///u.js"}`, `{} {}`} {
		if got, err := OpenCodeConfigContent(bad, p); err == nil {
			t.Errorf("%q: %s, want refused", bad, got)
		}
	}
}

// bunFor is the Bun the plugin's executable controls run on ($AUTODOC_TEST_BUN, else bun on PATH):
// the runtime opencode embeds. With none, the cell is skipped, unless $AUTODOC_TEST_BUN_REQUIRED
// says the gate has one, when its absence fails loudly.
func bunFor(t *testing.T) string {
	t.Helper()
	if b := os.Getenv("AUTODOC_TEST_BUN"); b != "" {
		return b
	}
	if b, err := exec.LookPath("bun"); err == nil {
		return b
	}
	if os.Getenv("AUTODOC_TEST_BUN_REQUIRED") != "" {
		t.Fatal("AUTODOC_TEST_BUN_REQUIRED is set and no bun was found ($AUTODOC_TEST_BUN, PATH)")
	}
	t.Skip("no bun ($AUTODOC_TEST_BUN, PATH): the plugin's executable controls need the runtime opencode embeds")
	return ""
}

// TestThePluginsBunControls runs the plugin's executable controls (the test files of opencode/) on
// Bun. autodoc-crew.test.js holds the waker through OpenCode 1's side: its registration (the latest
// session wins in either completion order, one run at a time; a stalled check or CLI cut at its
// bound, its child killed, and retried; a failed spawn contained; dispose cancelling and draining
// one in flight), and its socket (the fixed notice alone, the refusals, the modes). tui.test.js
// holds OpenCode 2's sides: the TUI's (the session made at load or found, the events it reads, what
// it shows) and the server's (the waker's name in the agent's shells).
func TestThePluginsBunControls(t *testing.T) {
	bun := bunFor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bun, "test", "./opencode/autodoc-crew.test.js", "./opencode/tui.test.js")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bun test: %v\n%s", err, out)
	}
	for _, file := range []string{"autodoc-crew.test.js", "tui.test.js"} {
		if !bytes.Contains(out, []byte(file)) {
			t.Errorf("bun test ran no cell of %s:\n%s", file, out)
		}
	}
	t.Logf("%s", out)
}

// TestThePluginLoadsFromItsURL: Bun, opencode's runtime, imports the plugin through the URL its
// OPENCODE_CONFIG_CONTENT gives (what `crew plugin --print-env` prints), as OpenCode 1 does: the
// folder's index.js, for a folder whose name a bare "file://"+path would misname. The parts OpenCode
// 2 loads are beside it.
func TestThePluginLoadsFromItsURL(t *testing.T) {
	bun := bunFor(t)
	for _, name := range []string{"team#1 50%41 ünï", "plain"} {
		dir := filepath.Join(t.TempDir(), name)
		path, err := WriteOpenCodePlugin(dir)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		content, err := OpenCodeConfigContent("", path)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		var cfg struct{ Plugin []string }
		if err := json.Unmarshal([]byte(content), &cfg); err != nil || len(cfg.Plugin) != 1 {
			t.Fatalf("%q: %s %v", name, content, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		cmd := exec.CommandContext(ctx, bun, "-e", `const m = await import(process.env.AUTODOC_PLUGIN_URL); if (typeof m.AutodocCrew !== "function") { console.error("no AutodocCrew"); process.exit(3) }`)
		cmd.Env = append(os.Environ(), "AUTODOC_PLUGIN_URL="+cfg.Plugin[0])
		b, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			t.Errorf("%q: bun could not load %s: %v\n%s", name, cfg.Plugin[0], err, b)
		}
		for _, part := range []string{"server.js", "tui.js"} {
			if _, err := os.Stat(filepath.Join(path, part)); err != nil {
				t.Errorf("%q: OpenCode 2's %s is not in the folder: %v", name, part, err)
			}
		}
	}
}
