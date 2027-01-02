package crew

import (
	"fmt"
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
// list takes the place of that one. Never told: the home folder and what holds it, and a folder that
// holds the files of Codex or of AutoDoc; nor any where the config can't be read.
func TestWhichWorkspaceACodexIsTold(t *testing.T) {
	home := realTemp(t)
	ws, data := filepath.Join(home, "notes"), filepath.Join(home, "data", "autodoc")
	gitFolder(t, filepath.Join(ws, "one", ".git"))
	write(t, filepath.Join(data, "a"), "")
	env := map[string]string{"HOME": home}
	told := func(what string, want ...string) {
		t.Helper()
		if got, why := codexRoots(ws, env, data, ""); why != "" || !slices.Equal(got, want) {
			t.Errorf("%s: %q, %q; want %q", what, got, why, want)
		}
	}
	not := func(ws, word string) {
		t.Helper()
		if got, why := codexRoots(ws, env, data, ""); got != nil || !strings.Contains(why, word) {
			t.Errorf("%s: %q, %q; want %q", ws, got, why, word)
		}
	}
	one := filepath.Join(ws, "one")
	told("no config", ws, one)
	config := filepath.Join(home, ".codex", "config.toml")
	write(t, config, "sandbox_mode = \"workspace-write\"\n[sandbox_workspace_write]\nwritable_roots = [\"~/mine\", \"near\", '"+ws+"']\n")
	told("the user's own", filepath.Join(home, "mine"), filepath.Join(home, ".codex", "near"), ws, one)
	env["CODEX_HOME"] = filepath.Join(home, "codex-work")
	told("another home of Codex, with none", ws, one)
	write(t, filepath.Join(env["CODEX_HOME"], "config.toml"), "writable_roots = [")
	not(ws, "can't be read")
	delete(env, "CODEX_HOME")

	not(home, "home folder")
	not(filepath.Dir(home), "home folder")
	not(filepath.VolumeName(home)+string(filepath.Separator), "home folder")
	not(filepath.Join(home, "data"), "of AutoDoc")
	not(data, "of AutoDoc")
	not(filepath.Join(home, ".codex"), "of Codex")
	not(filepath.Join(home, "gone"), "can't be read")
	t.Run("a link to the home folder", func(t *testing.T) {
		at := filepath.Join(realTemp(t), "home")
		link(t, home, at)
		not(at, "home folder")
	})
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
	in := SetupInput{Kind: KindCodex, Host: HostWindow, AgentDir: filepath.Join(home, "agent"), Workspace: ws, Env: map[string]string{"HOME": home}}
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
	in.Workspace = ""
	if s := setup(); strings.Contains(strings.Join(s.Server, " "), codexRootsKey) || len(s.Notices) != 0 {
		t.Errorf("one that may not write there: %q, %q", s.Server, s.Notices)
	}
	in.Workspace = home
	if s := setup(); strings.Contains(strings.Join(s.Server, " "), codexRootsKey) || len(s.Notices) != 1 || !strings.Contains(s.Notices[0], "home folder") {
		t.Errorf("the home folder: %q, %q", s.Server, s.Notices)
	}
	in.Kind, in.Workspace = KindClaude, ws
	if s := setup(); strings.Contains(strings.Join(s.Argv, " "), codexRootsKey) {
		t.Errorf("another kind: %q", s.Argv)
	}
}
