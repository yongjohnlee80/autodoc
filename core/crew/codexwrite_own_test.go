package crew

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// gitFolder makes dir what Git keeps a repository in.
func gitFolder(t *testing.T, dir string) {
	t.Helper()
	for _, d := range []string{"objects", "refs", "hooks"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(dir, "HEAD"), "ref: refs/heads/main\n")
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// realTemp is a test's folder by its own path, no link in it (macOS's is under one).
func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// link makes at a link to what, or skips the test where the user may make none.
func link(t *testing.T, what, at string) {
	t.Helper()
	if err := os.Symlink(what, at); err != nil {
		t.Skip("no links here: ", err)
	}
}

// TestEachRepositoryOfAWorkspaceIsARoot: Codex closes the .git of each folder it is told, and of no
// repository below one. So every repository is told: a folder of its own, a worktree's and a submodule's
// .git file, one in another. What is in a .git is no repository, nor is one behind a link.
func TestEachRepositoryOfAWorkspaceIsARoot(t *testing.T) {
	ws, other := realTemp(t), realTemp(t)
	in := func(p string) string { return filepath.Join(ws, filepath.FromSlash(p)) }
	gitFolder(t, in(".git"))
	gitFolder(t, in(".git/modules/sub")) // a submodule's, closed with the .git it is in
	write(t, in("sub/.git"), "gitdir: ../.git/modules/sub\n")
	gitFolder(t, in("a/one/.git"))
	gitFolder(t, in("a/one/vendor/in/.git"))
	gitFolder(t, in("project/.bare")) // a bare one that its folder's .git names
	write(t, in("project/.git"), "gitdir: ./.bare\n")
	write(t, in("project/work/.git"), "gitdir: "+in("project/.bare/worktrees/work")+"\n")
	write(t, in("notes/HEAD"), "a page of that name")
	gitFolder(t, filepath.Join(other, ".git"))
	t.Run("linked", func(t *testing.T) { link(t, other, in("elsewhere")) })

	got, why := repositoriesIn(ws, 50, 1000)
	slices.Sort(got)
	want := []string{in("a/one"), in("a/one/vendor/in"), in("project"), in("project/work"), in("sub")}
	if why != "" || !slices.Equal(got, want) {
		t.Fatalf("repositories %q, %q; want %q", got, why, want)
	}
}

// TestAWorkspaceCodexCantKeepClosedIsNotTold: too many repositories, counted no further than one more;
// too many folders; a .git that is a link; a repository that is no folder's .git. Each is told why.
func TestAWorkspaceCodexCantKeepClosedIsNotTold(t *testing.T) {
	many := realTemp(t)
	for i := range 4 {
		gitFolder(t, filepath.Join(many, fmt.Sprint(i), ".git"))
	}
	if got, why := repositoriesIn(many, 4, 100); why != "" || len(got) != 4 {
		t.Errorf("4 of at most 4: %q, %q", got, why)
	}
	if got, why := repositoriesIn(many, 3, 100); got != nil || !strings.Contains(why, "more than 3 repositories") {
		t.Errorf("4 of at most 3: %q, %q", got, why)
	}
	if got, why := repositoriesIn(many, 4, 4); got != nil || !strings.Contains(why, "too many folders") {
		t.Errorf("5 folders of at most 4: %q, %q", got, why)
	}

	bare := realTemp(t)
	gitFolder(t, filepath.Join(bare, "lone.git"))
	if got, why := repositoriesIn(bare, 50, 100); got != nil || !strings.Contains(why, "lone.git") {
		t.Errorf("a bare repository: %q, %q", got, why)
	}
	t.Run("a bare one by links", func(t *testing.T) { // as git takes one
		ws := realTemp(t)
		gitFolder(t, filepath.Join(ws, ".git", "kept"))
		if err := os.MkdirAll(filepath.Join(ws, "bare"), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, n := range []string{"HEAD", "objects", "refs"} {
			link(t, filepath.Join(ws, ".git", "kept", n), filepath.Join(ws, "bare", n))
		}
		if got, why := repositoriesIn(ws, 50, 100); got != nil || !strings.Contains(why, "bare") {
			t.Errorf("%q, %q", got, why)
		}
	})
	// a worktree of it names a folder in it: the repository itself stays open
	write(t, filepath.Join(bare, "work", ".git"), "gitdir: ../lone.git/worktrees/work\n")
	if got, why := repositoriesIn(bare, 50, 100); got != nil || why == "" {
		t.Errorf("a bare repository with a worktree: %q, %q", got, why)
	}

	for _, at := range []string{".git", "below/.git"} {
		t.Run(at, func(t *testing.T) {
			ws := realTemp(t)
			gitFolder(t, filepath.Join(ws, "kept"))
			if err := os.MkdirAll(filepath.Join(ws, "below"), 0o700); err != nil {
				t.Fatal(err)
			}
			link(t, filepath.Join(ws, "kept"), filepath.Join(ws, filepath.FromSlash(at)))
			if got, why := repositoriesIn(ws, 50, 100); got != nil || !strings.Contains(why, "is a link") {
				t.Errorf("%q, %q", got, why)
			}
		})
	}
}

// TestWhichWorkspaceACodexIsTold: the folders of the user's own config.toml stay, since a command line's
// list takes the place of that one. Never told: the home folder and what holds it; a workspace that is,
// holds or is in a folder of Codex's or AutoDoc's own; one that holds AutoDoc's config. Nor any where
// Codex's config can't be read.
func TestWhichWorkspaceACodexIsTold(t *testing.T) {
	home := realTemp(t)
	in := func(p string) string { return filepath.Join(home, filepath.FromSlash(p)) }
	ws, data, state, work := in("notes"), in("data/autodoc"), in("state/autodoc"), in("work")
	gitFolder(t, in("notes/one/.git"))
	for _, p := range []string{"data/autodoc/a", "data/autodoc/below/a", "state/autodoc/agent/kb/other/AGENTS.md", "work/lua/mine.lua", "work/lua/pack/init.lua", "work/notes/a.md", ".codex/rules/a"} {
		write(t, in(p), "")
	}
	env := map[string]string{"HOME": home}
	own, holding := []string{data, state, filepath.Join(work, "lua"), ""}, []string{work, ""}
	told := func(what, ws string, want ...string) {
		t.Helper()
		if got, why := codexRoots(ws, env, own, holding); why != "" || !slices.Equal(got, want) {
			t.Errorf("%s: %q, %q; want %q", what, got, why, want)
		}
	}
	not := func(ws, word string) {
		t.Helper()
		if got, why := codexRoots(ws, env, own, holding); got != nil || !strings.Contains(why, word) {
			t.Errorf("%s: %q, %q; want %q", ws, got, why, word)
		}
	}
	one := in("notes/one")
	told("no config", ws, ws, one)
	config := in(".codex/config.toml")
	write(t, config, "sandbox_mode = \"workspace-write\"\n[sandbox_workspace_write]\nwritable_roots = [\"~/mine\", \"near\", '"+ws+"']\n")
	told("the user's own", ws, in("mine"), in(".codex/near"), ws, one)
	env["CODEX_HOME"] = in("codex-work")
	told("another home of Codex, with none", ws, ws, one)
	write(t, in("codex-work/config.toml"), "writable_roots = [")
	not(ws, "can't be read")
	delete(env, "CODEX_HOME")
	write(t, config, "")
	told("beside the config that the user keeps with their work", in("work/notes"), in("work/notes"))

	not(home, "home folder")
	not(filepath.Dir(home), "home folder")
	not(filepath.VolumeName(home)+string(filepath.Separator), "home folder")
	for _, p := range []string{
		"data", "data/autodoc", "data/autodoc/below", // the data folder: what holds it, itself, what is in it
		"state", "state/autodoc/agent/kb/other", // another agent's folder, with what it is told
		"work/lua", "work/lua/pack", // the commands that AutoDoc runs
		".codex", ".codex/rules",
	} {
		not(in(p), "what runs outside the sandbox")
	}
	holding, own = []string{work}, nil
	not(work, "AutoDoc's config")
	own = []string{in("gone/autodoc")} // a folder of its own that isn't there yet
	if err := os.MkdirAll(in("gone"), 0o700); err != nil {
		t.Fatal(err)
	}
	not(in("gone"), "what runs outside the sandbox")
	not(in("nowhere"), "can't be read")
	t.Run("a link to the home folder", func(t *testing.T) {
		at := filepath.Join(realTemp(t), "home")
		link(t, home, at)
		not(at, "home folder")
		own = nil
		told("a workspace behind a link, by its own path", filepath.Join(at, "notes"), ws, one)
	})
	t.Run("a folder of its own behind a link", func(t *testing.T) {
		at := filepath.Join(realTemp(t), "data")
		link(t, data, at)
		own = []string{at}
		not(in("data/autodoc/below"), "what runs outside the sandbox")
		own = []string{filepath.Join(at, "below", "not", "there")} // yet
		not(in("data/autodoc/below"), "what runs outside the sandbox")
	})
}

// TestAFolderThatCantBeReadStopsTheLook: one that the user may not read is no way in for the agent
// either; any other failure could hide a repository.
func TestAFolderThatCantBeReadStopsTheLook(t *testing.T) {
	ws := realTemp(t)
	gitFolder(t, filepath.Join(ws, "one", ".git"))
	for err, told := range map[error]bool{fs.ErrPermission: true, fs.ErrInvalid: false} {
		read := func(dir string) ([]fs.DirEntry, error) {
			if filepath.Base(dir) == "one" {
				return nil, &fs.PathError{Op: "open", Path: dir, Err: err}
			}
			return os.ReadDir(dir)
		}
		if _, why := lookForRepositories(ws, 50, 100, read); (why == "") != told || !told && !strings.Contains(why, "its folder one can't be read") {
			t.Errorf("%v: %q", err, why)
		}
	}
}

// TestACodexIsToldItsWorkspaceWhereItsSandboxIs: on its own app-server's command line, or on its own
// where it has none; nothing of it for an agent that may not write there, and for no other kind. What
// isn't told is said.
func TestACodexIsToldItsWorkspaceWhereItsSandboxIs(t *testing.T) {
	home := realTemp(t)
	ws := filepath.Join(home, `a "quoted" one`)
	if err := os.MkdirAll(ws, 0o700); err != nil {
		ws = filepath.Join(home, "one") // a name that this system can't have
		if err := os.MkdirAll(ws, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	want := codexRootsKey + "=" + tomlValue([]string{ws})
	in := SetupInput{Kind: KindCodex, Host: HostWindow, System: "linux", AgentDir: filepath.Join(home, "agent"), Workspace: ws, Env: map[string]string{"HOME": home}}
	setup := func() Setup {
		t.Helper()
		s, err := SetupFor(in, "")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := setup(); !slices.Contains(s.Server, want) || slices.Contains(s.Argv, want) || len(s.Notices) != 0 {
		t.Errorf("its server %q, its own command line %q, notices %q", s.Server, s.Argv, s.Notices)
	}
	in.Command = []string{"codex"} // with no config.toml, and so read-only
	if _, err := os.Stat(codexSystemFolder); err != nil {
		if s := setup(); !slices.Contains(s.Server, want) || len(s.Notices) != 1 || !strings.Contains(s.Notices[0], "writes nowhere, its workspace included") {
			t.Errorf("read-only: %q, %q", s.Server, s.Notices)
		}
	}
	write(t, filepath.Join(home, ".codex", "config.toml"), "sandbox_mode = \"workspace-write\"\n")
	if s := setup(); !slices.Contains(s.Server, want) || len(s.Notices) != 0 {
		t.Errorf("workspace-write: %q, %q", s.Server, s.Notices)
	}
	in.Workspace = ""
	if s := setup(); strings.Contains(strings.Join(s.Server, " "), codexRootsKey) || len(s.Notices) != 0 {
		t.Errorf("one that may not write there: %q, %q", s.Server, s.Notices)
	}
	in.Workspace = home
	if s := setup(); strings.Contains(strings.Join(s.Server, " "), codexRootsKey) || len(s.Notices) != 1 || !strings.Contains(s.Notices[0], "home folder") {
		t.Errorf("the home folder: %q, %q", s.Server, s.Notices)
	}
	in.Workspace = ws
	for _, system := range []string{"darwin", "windows", ""} { // where nobody has shown it
		in.System = system
		if s := setup(); strings.Contains(strings.Join(s.Server, " "), codexRootsKey) || len(s.Notices) != 1 || !strings.Contains(s.Notices[0], "isn't known on this system") {
			t.Errorf("%q: %q, %q", system, s.Server, s.Notices)
		}
	}
	in.System, in.Workspace, in.ConfigDir = "linux", filepath.Join(home, "one"), filepath.Join(home, "one", "config")
	if err := os.MkdirAll(in.ConfigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if s := setup(); len(s.Notices) != 1 || !strings.Contains(s.Notices[0], "AutoDoc's config") {
		t.Errorf("one that holds AutoDoc's config: %q, %q", s.Server, s.Notices)
	}
	in.ConfigDir, in.Own = "", []string{filepath.Join(home, "one", "state")}
	if s := setup(); len(s.Notices) != 1 || !strings.Contains(s.Notices[0], "what runs outside the sandbox") {
		t.Errorf("one that holds AutoDoc's own: %q, %q", s.Server, s.Notices)
	}
	in.Own = nil
	in.Kind, in.Workspace = KindClaude, ws
	if s := setup(); strings.Contains(strings.Join(s.Argv, " "), codexRootsKey) {
		t.Errorf("another kind: %q", s.Argv)
	}
}

// TestACodexThatIsReadOnlyIsSaid: the folders count only in Codex's workspace-write mode. Said is what is
// sure: the user's own read-only, and no mode at all, Codex's default. Where anything else may set the
// mode, nothing is.
func TestACodexThatIsReadOnlyIsSaid(t *testing.T) {
	home := realTemp(t)
	ws, agent, config := filepath.Join(home, "notes"), filepath.Join(home, "state", "cody"), filepath.Join(home, ".codex", "config.toml")
	for _, d := range []string{ws, agent} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	system := filepath.Join(home, "etc", "codex")
	in := SetupInput{Kind: KindCodex, Host: HostWindow, System: "linux", AgentDir: agent, Workspace: ws, Env: map[string]string{"HOME": home}}
	trusts := func(dir string) string { return "[projects.'" + dir + "']\ntrust_level = \"trusted\"\n" }
	plain := []string{"codex"}
	for _, c := range []struct {
		name, config string // "-": no file
		command      []string
		want         string
	}{
		{"no config", "-", plain, `put sandbox_mode = "workspace-write" at the top of ~/.codex/config.toml`},
		{"no mode", "model = \"x\"\n", plain, `put sandbox_mode = "workspace-write" at the top of ~/.codex/config.toml`},
		{"read-only", "sandbox_mode = \"read-only\"\n", plain, "read-only, as ~/.codex/config.toml says"},
		{"read-only, its folder trusted", "sandbox_mode = \"read-only\"\n" + trusts(agent), plain, "read-only, as ~/.codex/config.toml says"},
		{"the workspace trusted, which is not where it starts", trusts(ws), plain, `put sandbox_mode = "workspace-write" at the top of ~/.codex/config.toml`},
		{"its folder not trusted, where Codex writes all the same", "[projects.'" + agent + "']\ntrust_level = \"untrusted\"\n", plain, ""},
		{"one above it not trusted", "[projects.'" + home + "']\ntrust_level = \"untrusted\"\n", plain, ""},
		{"another option", "-", []string{"codex", "--model", "x", "-c", "model_reasoning_effort=high"}, `put sandbox_mode = "workspace-write" at the top of ~/.codex/config.toml`},
		{"workspace-write", "sandbox_mode = \"workspace-write\"\n", plain, ""},
		{"its folder trusted", trusts(agent), plain, ""},
		{"one above it trusted", trusts(home), plain, ""},
		{"a profile", "profile = \"mine\"\n", plain, ""},
		{"permissions of its own", "default_permissions = \"mine\"\n", plain, ""},
		{"a config that can't be read", "sandbox_mode = [", plain, ""},
		{"a command the host can't say", "-", nil, ""},
		{"its command's mode", "-", []string{"codex", "-s", "workspace-write"}, ""},
		{"its command's mode, in one word", "-", []string{"codex", "--sandbox=workspace-write"}, ""},
		{"its command's profile", "-", []string{"codex", "--profile", "mine"}, ""},
		{"another folder to start in", "-", []string{"codex", "--cd", ws}, ""},
		{"another folder, in one word", "-", []string{"codex", "-C" + ws}, ""},
		{"its command's setting", "-", []string{"codex", "-c", "sandbox_mode=workspace-write"}, ""},
	} {
		if c.config == "-" {
			_ = os.RemoveAll(filepath.Dir(config))
		} else {
			write(t, config, c.config)
		}
		if got := codexReadOnly(in, c.command, system); (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	in.Env["CODEX_HOME"] = realTemp(t)
	if got, want := codexReadOnly(in, plain, system), filepath.Join(in.Env["CODEX_HOME"], "config.toml"); !strings.Contains(got, want) {
		t.Errorf("another home of Codex: %q, want %q", got, want)
	}
	delete(in.Env, "CODEX_HOME")
	_ = os.RemoveAll(filepath.Dir(config))
	silent := func(name string, in SetupInput) {
		t.Helper()
		if got := codexReadOnly(in, plain, system); got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
	nvim, none := in, in
	nvim.Host, none.AgentDir = HostNvim, ""
	silent("a host that may start it in the user's project", nvim)
	silent("no folder of its own", none)
	managed := filepath.Join(filepath.Dir(config), "managed_config.toml")
	write(t, managed, "")
	silent("a managed config in Codex's home", in)
	_ = os.Remove(managed)
	for _, name := range []string{"config.toml", "managed_config.toml", "requirements.toml"} {
		write(t, filepath.Join(system, name), "")
		silent("the system's "+name, in)
		_ = os.RemoveAll(system)
	}
	if codexReadOnly(in, plain, system) == "" {
		t.Error("with all of them gone it is silent")
	}
}
