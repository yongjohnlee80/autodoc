package crew

// WHERE A CODEX AGENT MAY WRITE (docs/decisions/crew.md#a-codex-agent-writes-in-its-workspace).
// Codex runs an agent's commands in a sandbox that writes in the agent's own folder and in the
// folders it is told. It keeps `.git` closed at each of those, but not that of a repository further
// down, whose hooks run outside the sandbox at the user's next commit. So the workspace's folder is
// told together with every repository below it.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	// CodexReposMost is how many repositories below a workspace's folder Codex is told: its sandbox is
	// made anew for each command, and takes longer with each (0.2 s at 50, 0.9 s at 150; at 330 the
	// command line that makes it is too long, and nothing runs: codex-cli 0.178.0 on Linux).
	CodexReposMost = 50
	// codexFoldersMost bounds the look for them.
	codexFoldersMost = 200_000
)

// codexRootsKey is Codex's setting of the folders its sandbox writes in beside the one it starts in.
// A value on the command line takes the place of the one in its config.toml.
const codexRootsKey = "sandbox_workspace_write.writable_roots"

// codexRoots is that setting's value for an agent of the workspace whose folder is workspace: the
// folders the user's own config.toml has, that folder, and each repository below it. why is why
// AutoDoc doesn't tell Codex of it, "" when it does; what the user's config says then stands as it is.
// Never told is a workspace that is, holds or is in a folder whose files say what runs outside the
// sandbox, Codex's home and those of own (AutoDoc's), or that is or holds one of holding.
func codexRoots(workspace string, env map[string]string, own, holding []string) (roots []string, why string) {
	workspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return nil, "the folder can't be read"
	}
	home, codexHome := codexHomes(env)
	if holds(workspace, home) {
		return nil, "it is your home folder, or holds it"
	}
	for _, o := range append([]string{codexHome}, own...) {
		if holds(workspace, o) || holds(o, workspace) {
			return nil, "it has files of Codex's or AutoDoc's own, which say what runs outside the sandbox"
		}
	}
	for _, h := range holding {
		if holds(workspace, h) {
			return nil, "it holds AutoDoc's config"
		}
	}
	theirs, err := codexOwnRoots(codexHome, home)
	if err != nil {
		return nil, "Codex's config.toml can't be read, and the folders it lists would be lost"
	}
	repos, why := repositoriesIn(workspace, CodexReposMost, codexFoldersMost)
	if why != "" {
		return nil, why
	}
	for _, r := range slices.Concat(theirs, []string{workspace}, repos) {
		if !slices.Contains(roots, r) {
			roots = append(roots, r)
		}
	}
	return roots, ""
}

// codexHomes are the user's home folder and Codex's, for an agent started with env.
func codexHomes(env map[string]string) (home, codexHome string) {
	if home = env["HOME"]; home == "" {
		home, _ = os.UserHomeDir()
	}
	if codexHome = env["CODEX_HOME"]; codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	return home, codexHome
}

// codexSystemFolder is where a system keeps what Codex reads beside the user's config.toml: a config.toml
// of its own, and an administrator's managed_config.toml and requirements.toml, which go over the user's.
const codexSystemFolder = "/etc/codex"

// codexReadOnly is what the user is told of the agent of in where it runs its commands read-only, and the
// folders it is told count for nothing: the user's config.toml says so, or sets no mode, and that is Codex's default in a
// folder that the user never told it to trust or not (codex-cli 0.178.0). "" where it isn't, and where AutoDoc can't tell:
// with an option of the command (command, nil when the host can't say it) or a setting beside the mode
// that may decide, and with a folder of Codex's on the system (system). Nor where the agent doesn't start
// in a folder of its own, as its trust counts then: only a window is known to start it there.
func codexReadOnly(in SetupInput, command []string, system string) string {
	if command == nil || in.Host != HostWindow || in.AgentDir == "" {
		return ""
	}
	for _, w := range command[min(1, len(command)):] {
		for _, option := range []string{"-s", "-p", "-C", "--sandbox", "--profile", "--cd", "--worktree", "--cloud", "--full-auto", "--approve-for-me", "--yolo", "--dangerously-bypass-approvals-and-sandbox"} {
			if strings.HasPrefix(w, option) {
				return ""
			}
		}
		for _, setting := range []string{"sandbox_mode", "permissions", "profile", "trust_level"} {
			if strings.Contains(w, setting) {
				return ""
			}
		}
	}
	if _, err := os.Stat(system); err == nil {
		return ""
	}
	home, codexHome := codexHomes(in.Env)
	if _, err := os.Stat(filepath.Join(codexHome, "managed_config.toml")); err == nil {
		return ""
	}
	var c struct {
		Mode        string `toml:"sandbox_mode"`
		Profile     string `toml:"profile"`
		Permissions any    `toml:"default_permissions"`
		Projects    map[string]struct {
			Trust string `toml:"trust_level"`
		} `toml:"projects"`
	}
	path := filepath.Join(codexHome, "config.toml")
	shown := path
	if rel, err := filepath.Rel(home, path); err == nil && filepath.IsLocal(rel) {
		shown = "~/" + filepath.ToSlash(rel)
	}
	if _, err := toml.DecodeFile(path, &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if c.Profile != "" || c.Permissions != nil {
		return ""
	}
	switch c.Mode {
	case "read-only":
		return fmt.Sprintf("Codex is read-only, as %s says: this agent writes nowhere, its workspace included, unless you let it in Codex", shown)
	case "":
		for p, project := range c.Projects {
			if project.Trust != "" && holds(p, in.AgentDir) { // either word: its default is then workspace-write (codex-cli 0.178.0)
				return ""
			}
		}
		return fmt.Sprintf("Codex is read-only: this agent writes nowhere, its workspace included, unless you let it in Codex. To let it always, put sandbox_mode = \"workspace-write\" at the top of %s and start it again", shown)
	}
	return ""
}

// holds is whether folder is inner or one above it, links followed; false for one of "".
func holds(folder, inner string) bool {
	if folder == "" || inner == "" {
		return false
	}
	rel, err := filepath.Rel(realPath(folder), realPath(inner))
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// realPath is path with the links of what is there of it followed.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	if up := filepath.Dir(path); up != path {
		return filepath.Join(realPath(up), filepath.Base(path))
	}
	return path
}

// codexOwnRoots are the folders that the config.toml of Codex's home lists, absolute, as Codex reads
// them there: a relative one is that home's, and ~ the user's (codex-cli 0.178.0, by its own sandbox);
// on a command line a relative one would be the agent's folder's. None without the file.
func codexOwnRoots(codexHome, home string) ([]string, error) {
	var c struct {
		Sandbox struct {
			Roots []string `toml:"writable_roots"`
		} `toml:"sandbox_workspace_write"`
	}
	if _, err := toml.DecodeFile(filepath.Join(codexHome, "config.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for i, r := range c.Sandbox.Roots {
		if rest, ok := strings.CutPrefix(r, "~/"); ok {
			r = filepath.Join(home, rest)
		} else if !filepath.IsAbs(r) {
			r = filepath.Join(codexHome, r)
		}
		c.Sandbox.Roots[i] = r
	}
	return c.Sandbox.Roots, nil
}

// repositoriesIn are the folders below root that have a `.git` of their own, a folder or the file of a
// worktree or a submodule: told of each, Codex closes that `.git` and the folder such a file names. why
// is why root can't be told, "" when it can: more than most of them, more than folders folders to look
// through, or a repository that Codex can't close. Those are one whose `.git` is a link, with which its
// sandbox runs no command at all (root's own too), and one that is no folder's `.git` and no such file
// names, as a bare one. It follows no link.
func repositoriesIn(root string, most, folders int) (repos []string, why string) {
	return lookForRepositories(root, most, folders, os.ReadDir)
}

// lookForRepositories is repositoriesIn, each folder read by read.
func lookForRepositories(root string, most, folders int, read func(string) ([]fs.DirEntry, error)) (repos []string, why string) {
	var open []string // repositories with no `.git` of a folder's above them
	named := map[string]bool{}
	rel := func(p string) string { r, _ := filepath.Rel(root, p); return r }
	for next := []string{root}; len(next) > 0; {
		dir := next[len(next)-1]
		next = next[:len(next)-1]
		if folders--; folders < 0 {
			return nil, "it has too many folders to look for repositories in"
		}
		entries, err := read(dir)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				continue // what the user can't read, the agent can't either
			}
			return nil, fmt.Sprintf("its folder %s can't be read, so a repository there could stay open", rel(dir))
		}
		var head, objects, refs bool
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			switch e.Name() {
			case ".git":
				if e.Type()&fs.ModeSymlink != 0 {
					return nil, fmt.Sprintf("%s is a link, with which Codex runs no command", rel(p))
				}
				if dir != root {
					if repos = append(repos, dir); len(repos) > most {
						return nil, fmt.Sprintf("it has more than %d repositories, and Codex can't keep the .git of so many closed: start the agent for a smaller workspace", most)
					}
				}
				if e.Type().IsRegular() {
					named[gitFolderOf(p)] = true
				}
				continue // what is in it is closed
			case "HEAD":
				head = true // whatever it is: git takes links for these three
			case "objects":
				objects = true
			case "refs":
				refs = true
			}
			if e.IsDir() {
				next = append(next, p)
			}
		}
		if head && objects && refs {
			open = append(open, dir)
		}
	}
	for _, r := range open {
		if !named[r] {
			return nil, fmt.Sprintf("Codex can't keep the repository %s closed, as it is no folder's .git", rel(r))
		}
	}
	return repos, ""
}

// gitFolderOf is the folder that the `.git` file at path names, "" for none.
func gitFolderOf(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	to, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok {
		return ""
	}
	to = strings.TrimSpace(to)
	if !filepath.IsAbs(to) {
		to = filepath.Join(filepath.Dir(path), to)
	}
	if real, err := filepath.EvalSymlinks(to); err == nil {
		to = real
	}
	return filepath.Clean(to)
}

// codexWrites is the argument that lets the agent of in write in its workspace (in.Workspace), none for
// one that isn't to; when AutoDoc doesn't tell Codex of that folder, or Codex is read-only all the same,
// s says why to the user.
func codexWrites(in SetupInput, s *Setup) []string {
	if in.Workspace == "" {
		return nil
	}
	roots, why := []string(nil), "Codex's sandbox isn't known on this system yet: whether it keeps a repository's .git closed"
	if in.System == "linux" {
		roots, why = codexRoots(in.Workspace, in.Env, append([]string{in.DataDir, in.AgentDir}, in.Own...), []string{in.ConfigDir})
	}
	if why != "" {
		s.Notices = append(s.Notices, fmt.Sprintf("AutoDoc doesn't let this Codex agent write in its workspace's folder %s: %s", in.Workspace, why))
		return nil
	}
	if said := codexReadOnly(in, in.Command, codexSystemFolder); said != "" {
		s.Notices = append(s.Notices, said)
	}
	return []string{"-c", codexRootsKey + "=" + tomlValue(roots)}
}
