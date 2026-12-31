package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/core/kbtype"
	"github.com/yongjohnlee80/autodoc/core/store"
)

const testKBManifest = `format = 1
name = "zettelkasten.kb"
title = "Zettelkasten"
description = "linked notes"

[workspace]
include = ["**/*.md"]
embedding_policy = "never"
schema = "_schema/frontmatter.yaml"

[[folder]]
path = "permanent"
purpose = "one idea per note"

[[folder]]
path = "_schema"
purpose = "the frontmatter types"
`

// testKBType writes a valid KB type repo, with extra files under permanent/, and reads it.
func testKBType(t *testing.T, extra int) *kbtype.Type {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"kbtype.toml":                   testKBManifest,
		"tree/AGENTS.md":                "# Agents of {{kb_type.name}}\n",
		"tree/ABOUT.md":                 "---\nkb_type_commit: \"{{kb_type.commit}}\"\n---\n",
		"tree/permanent/ABOUT.md":       "# permanent/\n",
		"tree/_schema/_ABOUT.md":        "# _schema/\n",
		"tree/_schema/frontmatter.yaml": "version: 2\nstrict: false\ndiscriminator: type\ncommon:\n  type: {type: string}\n",
	}
	for i := range extra {
		files[fmt.Sprintf("tree/permanent/note-%03d.md", i)] = "a note\n"
	}
	for rel, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ty, err := kbtype.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return ty
}

const testKBCommit = "0123456789abcdef0123456789abcdef01234567"

// stagedAs is a stager answering ty for every URL, each in a stage directory of its own.
func stagedAs(t *testing.T, ty *kbtype.Type) func(context.Context, string) stagedKBType {
	return func(_ context.Context, url string) stagedKBType {
		stage, err := os.MkdirTemp(t.TempDir(), "stage-")
		if err != nil {
			return stagedKBType{url: url, err: err}
		}
		return stagedKBType{url: url, stage: stage, commit: testKBCommit, t: ty}
	}
}

// openAdd opens the add dialog and waits for it.
func (r *running) openAdd(t *testing.T) {
	t.Helper()
	r.h.p.Post(r.h.startAddWorkspace)
	r.s.WaitForText(t, "add a workspace")
}

// pickKB picks row i of the KB type field and waits until a type is staged.
func (r *running) pickKB(t *testing.T, i int) {
	t.Helper()
	r.h.p.Post(func() { r.h.kbTypePicked(i) })
	r.s.WaitFor(t, "the KB type staged", func(string) bool { return onLoop(r, func() bool { return r.h.kbStaged != nil }) })
}

// An add with a KB type creates the type's files and AutoDoc's KB_OPERATIONS.md under the new
// root, then saves the type's proposed settings where the dialog's fields were left as they opened.
func TestAKBTypeIsAppliedOnAdd(t *testing.T) {
	d := startManaged(t, map[string]string{"kb": fileDir(t, "a.md", "# A\n")})
	r := runTUI(t, NewSession(d.sock, nil), Options{})
	r.s.WaitFor(t, "the workspaces", func(string) bool { return len(r.listed()) > 0 })
	r.h.kbStage = stagedAs(t, testKBType(t, 0))
	root := t.TempDir()
	r.openAdd(t)
	r.pickKB(t, 2) // Zettelkasten
	r.s.WaitForText(t, "permanent/")
	r.saveForm(func(f *settingsForm) { f.name, f.root = "zk", root })
	r.s.WaitForText(t, "added workspace zk as Zettelkasten")
	for _, rel := range []string{"AGENTS.md", "ABOUT.md", "permanent/ABOUT.md", "_schema/_ABOUT.md", "_schema/frontmatter.yaml", "KB_OPERATIONS.md"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("%s was not created: %v", rel, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "ABOUT.md")); !strings.Contains(string(b), testKBCommit) {
		t.Errorf("the root ABOUT.md does not record the commit: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "KB_OPERATIONS.md")); strings.Contains(string(b), "{{autodoc_version}}") {
		t.Error("KB_OPERATIONS.md was not rendered")
	}
	ws, err := d.db.Workspaces(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var zk *store.WorkspaceInfo
	for i := range ws {
		if ws[i].Name == "zk" {
			zk = &ws[i]
		}
	}
	if zk == nil {
		t.Fatal("zk was not stored")
	}
	if !slices.Equal(zk.Include, []string{"**/*.md"}) || zk.EmbeddingPolicy != store.EmbeddingNever {
		t.Errorf("the type's settings were not saved: include %v, embedding %q", zk.Include, zk.EmbeddingPolicy)
	}
	if onLoop(r, func() bool { return r.h.kbStaged != nil }) {
		t.Error("the stage was kept after the add")
	}
}

// A field the user changed keeps their value; the type's applies only to a field left as opened.
func TestAKBTypesSettingsGiveWayToTheUsers(t *testing.T) {
	b := baseFor(kbInfo())
	b.adding = true
	ty := testKBType(t, 0)
	f := b.form()
	got := b.withKBType(f, ty)
	if got.include != "**/*.md" || got.schema != "_schema/frontmatter.yaml" || policyChoices[got.policy] != store.EmbeddingNever {
		t.Errorf("untouched fields: include %q, schema %q, policy %q", got.include, got.schema, policyChoices[got.policy])
	}
	f.include, f.schema = "notes/**/*.md", "mine.yaml"
	got = b.withKBType(f, ty)
	if got.include != "notes/**/*.md" || got.schema != "mine.yaml" {
		t.Errorf("the user's fields were replaced: include %q, schema %q", got.include, got.schema)
	}
}

// A slow pick that finishes after a later one never lands: the later is staged, the slow one's
// stage is removed unseen. None after a pending pick likewise leaves nothing staged.
func TestAStaleKBTypePickNeverLands(t *testing.T) {
	d := startManaged(t, map[string]string{"kb": fileDir(t, "a.md", "# A\n")})
	r := runTUI(t, NewSession(d.sock, nil), Options{})
	r.s.WaitFor(t, "the workspaces", func(string) bool { return len(r.listed()) > 0 })
	ty := testKBType(t, 0)
	release := map[string]chan struct{}{}
	stages := map[string]string{}
	for _, c := range builtinKBTypes {
		release[c.url] = make(chan struct{})
		stages[c.url] = filepath.Join(t.TempDir(), c.name)
		if err := os.MkdirAll(stages[c.url], 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.h.kbStage = func(ctx context.Context, url string) stagedKBType {
		select {
		case <-release[url]:
		case <-ctx.Done():
		}
		return stagedKBType{url: url, stage: stages[url], commit: testKBCommit, t: ty}
	}
	a, b := builtinKBTypes[0].url, builtinKBTypes[1].url
	r.openAdd(t)
	r.h.p.Post(func() { r.h.kbTypePicked(1) }) // A, held
	r.h.p.Post(func() { r.h.kbTypePicked(2) }) // B
	close(release[b])
	r.s.WaitFor(t, "B staged", func(string) bool {
		return onLoop(r, func() bool { return r.h.kbStaged != nil && r.h.kbStaged.url == b })
	})
	close(release[a])
	r.s.WaitFor(t, "A's stage removed", func(string) bool { _, err := os.Stat(stages[a]); return os.IsNotExist(err) })
	if got := onLoop(r, func() string { return r.h.kbStaged.url }); got != b {
		t.Fatalf("the staged type is %s, want %s", got, b)
	}
	// None while C is still staging: nothing staged, C removed unseen
	c := builtinKBTypes[2].url
	r.h.p.Post(func() { r.h.kbTypePicked(3) })
	r.h.p.Post(func() { r.h.kbTypePicked(0) })
	close(release[c])
	r.s.WaitFor(t, "C's stage removed", func(string) bool { _, err := os.Stat(stages[c]); return os.IsNotExist(err) })
	if onLoop(r, func() bool { return r.h.kbStaged != nil }) {
		t.Fatal("a type is staged after None")
	}
	if _, err := os.Stat(stages[b]); !os.IsNotExist(err) {
		t.Fatal("B's stage was kept after another pick")
	}
}

// A pick that is no KB type says why under the field, and stages nothing.
func TestAPickThatIsNoKBTypeSaysWhy(t *testing.T) {
	d := startManaged(t, map[string]string{"kb": fileDir(t, "a.md", "# A\n")})
	r := runTUI(t, NewSession(d.sock, nil), Options{})
	r.s.WaitFor(t, "the workspaces", func(string) bool { return len(r.listed()) > 0 })
	r.h.kbStage = func(_ context.Context, url string) stagedKBType {
		return stagedKBType{url: url, err: errors.New("no kbtype.toml at its root")}
	}
	r.openAdd(t)
	r.h.p.Post(func() { r.h.kbTypePicked(1) })
	summary := func() string {
		return onLoop(r, func() string { v, _ := r.h.p.Tree().Source("App.kbTypeSummary"); return v.Raw })
	}
	r.s.WaitFor(t, "the refusal", func(string) bool { return summary() == "not a KB type: no kbtype.toml at its root" })
	if onLoop(r, func() bool { return r.h.kbStaged != nil }) {
		t.Fatal("a type is staged after a refused pick")
	}
}

// TestAPartialKBTypeFollowsARename: the added workspace is renamed by another client before the window reads it
// back. The dialog opens again under the name it has, and Save finishes the type there and renames nothing.
func TestAPartialKBTypeFollowsARename(t *testing.T) {
	d := startManaged(t, map[string]string{"kb": fileDir(t, "a.md", "# A\n")})
	sess, other := NewSession(d.sock, nil), anotherClient(t, d.sock)
	sess.SetAfterCall(func(method string) {
		if method == "workspace.add" {
			if _, err := other.Call(context.Background(), "workspace.rename", "zk", "zz"); err != nil {
				t.Error(err)
			}
		}
	})
	r := runTUI(t, sess, Options{})
	r.waitWithin(t, "the workspaces", daemonWait, func() bool { return len(r.listed()) > 0 })
	r.h.kbStage = stagedAs(t, testKBType(t, 0))
	root := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "permanent")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	r.openAdd(t)
	r.pickKB(t, 2)
	r.saveForm(func(f *settingsForm) { f.name, f.root = "zk", root })
	r.s.WaitForText(t, "workspace settings · zz")
	r.s.WaitForText(t, "stopped part way")
	says := func(source string) string {
		return onLoop(r, func() string { v, _ := r.h.p.Tree().Source(source); return v.Raw })
	}
	if name, help := says("App.settingsName"), says("App.settingsHelp"); name != "zz" || strings.Contains(help, "zk") {
		t.Errorf("the dialog has the name %q, and says %q; want zz", name, help)
	}
	if err := os.Remove(filepath.Join(root, "permanent")); err != nil {
		t.Fatal(err)
	}
	r.saveForm(func(*settingsForm) {})
	r.waitWithin(t, "the type finished", daemonWait, func() bool {
		_, err := os.Stat(filepath.Join(root, "permanent", "ABOUT.md"))
		return err == nil
	})
	r.waitWithin(t, "the resume dropped", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.kbResume == nil }) })
	ws, err := d.db.Workspaces(context.Background())
	if err != nil || !slices.ContainsFunc(ws, func(w store.WorkspaceInfo) bool { return w.Name == "zz" }) {
		t.Errorf("the stored workspaces are %+v (%v), want zz among them, as it was renamed", ws, err)
	}
}

// A type whose files stop part way reopens the dialog on the workspace it added, saying what
// landed, with no second add; that dialog's Save finishes the type there, and nowhere else.
func TestAPartialKBTypeReopensOnTheAddedWorkspace(t *testing.T) {
	kbRoot := fileDir(t, "a.md", "# A\n")
	d := startManaged(t, map[string]string{"kb": kbRoot})
	r := runTUI(t, NewSession(d.sock, nil), Options{})
	r.s.WaitFor(t, "the workspaces", func(string) bool { return len(r.listed()) > 0 })
	r.h.kbStage = stagedAs(t, testKBType(t, 0))
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "permanent")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	r.openAdd(t)
	r.pickKB(t, 2)
	r.saveForm(func(f *settingsForm) { f.name, f.root = "zk", root })
	r.s.WaitForText(t, "workspace settings · zk")
	r.s.WaitForText(t, "stopped part way")
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("a file was created outside the root: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(root, "AGENTS.md")); err != nil {
		t.Fatal("the files before the refused one did not land")
	}
	if ws, _ := d.db.Workspaces(context.Background()); len(ws) != 2 {
		t.Fatalf("%d workspaces stored; want kb and zk", len(ws))
	}
	// the obstacle gone, the reopened dialog's Save finishes the type on zk: no second add, and
	// nothing written into kb, the workspace in use
	if err := os.Remove(filepath.Join(root, "permanent")); err != nil {
		t.Fatal(err)
	}
	r.saveForm(func(*settingsForm) {})
	r.s.WaitFor(t, "the type finished on zk", func(string) bool {
		_, err := os.Stat(filepath.Join(root, "permanent", "ABOUT.md"))
		return err == nil
	})
	for _, rel := range []string{"AGENTS.md", "permanent", "KB_OPERATIONS.md"} {
		if _, err := os.Stat(filepath.Join(kbRoot, rel)); err == nil {
			t.Errorf("%s was written into kb, not zk", rel)
		}
	}
	if ws, _ := d.db.Workspaces(context.Background()); len(ws) != 2 {
		t.Fatalf("the resume added a workspace: %d stored", len(ws))
	}
	// the loop drops the resume once the type has finished, just after its last file lands: wait for
	// it rather than read it once
	r.s.WaitFor(t, "the resume dropped once it finished", func(string) bool {
		return onLoop(r, func() bool { return r.h.kbResume == nil })
	})
}

// A plan longer than one call is sent in batches, and all of it lands. The add and its two batches
// are the daemon's work, 71 files written: on a loaded Windows runner more than a fixed bound at
// times (6 s ran out with the files still arriving), so the cell waits for them for as long as they
// keep landing, a stretch of daemonWait with none failing it, then for the toast.
func TestAKBTypeIsSentInBatches(t *testing.T) {
	d := startManaged(t, map[string]string{"kb": fileDir(t, "a.md", "# A\n")})
	r := runTUI(t, NewSession(d.sock, nil), Options{})
	r.s.WaitFor(t, "the workspaces", func(string) bool { return len(r.listed()) > 0 })
	r.h.kbStage = stagedAs(t, testKBType(t, 70))
	root := t.TempDir()
	r.openAdd(t)
	r.pickKB(t, 2)
	r.saveForm(func(f *settingsForm) { f.name, f.root = "zk", root })
	r.waitProgress(t, "the type's files in permanent/", daemonWait, 71, func() int {
		entries, _ := os.ReadDir(filepath.Join(root, "permanent"))
		return len(entries)
	})
	r.waitWithin(t, "the add's toast", daemonWait, func() bool {
		return strings.Contains(r.s.String(), "added workspace zk as Zettelkasten")
	})
	entries, err := os.ReadDir(filepath.Join(root, "permanent"))
	if err != nil || len(entries) != 71 {
		t.Fatalf("permanent/ holds %d files, want 71: %v", len(entries), err)
	}
}

// A KB type is staged over https:// only: git's other transports (ext::, file://, a local path)
// are refused before git runs, so nothing in a type's URL can run a command.
func TestAKBTypeIsClonedOverHTTPSOnly(t *testing.T) {
	for _, url := range []string{"ext::sh -c touch% /tmp/pwned", "file:///tmp/a-type", "/tmp/a-type", "git@github.com:x/y.git", "http://example.com/x"} {
		s := stageKBType(context.Background(), nil, url)
		if s.err == nil || !strings.Contains(s.err.Error(), "https://") || s.stage != "" {
			t.Errorf("%q: %v, stage %q; want refused before any clone", url, s.err, s.stage)
		}
	}
}

// New Folder creates the folder the root field names (a leading ~ is home), and says why when it
// can't: a relative path, a folder or file there already, a parent it can't create in.
func TestNewFolderMakesTheRoot(t *testing.T) {
	d := startManaged(t, map[string]string{"kb": fileDir(t, "a.md", "# A\n")})
	r := runTUI(t, NewSession(d.sock, nil), Options{})
	r.s.WaitFor(t, "the workspaces", func(string) bool { return len(r.listed()) > 0 })
	r.openAdd(t)
	base := t.TempDir()
	fresh := filepath.Join(base, "zk", "notes")
	r.h.p.Post(func() { r.h.newRootFolder(fresh) })
	r.s.WaitFor(t, "a notice", func(string) bool { return r.noticed("created " + fresh) })
	if info, err := os.Stat(fresh); err != nil || !info.IsDir() {
		t.Fatalf("the folder was not created: %v", err)
	}
	r.h.p.Post(func() { r.h.newRootFolder(fresh) })
	r.s.WaitFor(t, "a notice", func(string) bool { return r.noticed("exists already") })
	file := filepath.Join(base, "a-file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.h.p.Post(func() { r.h.newRootFolder(file) })
	r.s.WaitFor(t, "a notice", func(string) bool { return r.noticed("is a file") })
	r.h.p.Post(func() { r.h.newRootFolder(filepath.Join(file, "under")) })
	r.s.WaitFor(t, "a notice", func(string) bool { return r.noticed("New Folder: mkdir") })
	r.h.p.Post(func() { r.h.newRootFolder("relative/path") })
	r.s.WaitFor(t, "a notice", func(string) bool { return r.noticed("type the folder's full path") })
	home := t.TempDir()
	r.h.p.Post(func() {
		r.h.seams.env = r.h.seams.env.With("HOME="+home, "USERPROFILE="+home)
		r.h.newRootFolder("~/from-home")
	})
	r.s.WaitFor(t, "~ made under home", func(string) bool { _, err := os.Stat(filepath.Join(home, "from-home")); return err == nil })
}
