package osaudit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// NO PROGRAM OPENS A WINDOW (docs/decisions/platforms.md#each-os-concern-is-one-package).
//
// AutoDoc's own window and its daemon have no console on Windows, and a console program that one of them
// starts plainly gets a console window of its own. So os/exec's commands are made inside proctree.NoWindow,
// and those that are not are listed here, each with why it opens none.

// shownElsewhere are the files whose commands go without proctree.NoWindow, how many, and why that is well.
var shownElsewhere = map[string]struct {
	n   int
	why string
}{
	"app/crewbridge_unix.go":              {1, "not on Windows"},
	"internal/agentserver/server_unix.go": {1, "not on Windows"},
	"core/crew/claude.go":                 {1, "run by `autodoc crew setup`, on whose console it is"},
	"core/crew/setup.go":                  {1, "run by `autodoc crew setup`, on whose console it is"},
	"core/crew/wakecodex.go":              {1, "reaches Codex's server at a Unix socket, which it has not on Windows"},
	"core/hostprobe/nvidia.go":            {1, "has a noWindow of its own: core imports nothing of internal"},
	"internal/client/spawn.go":            {1, "proctree.StartDetached: no console at all"},
	"internal/sessionhost/start.go":       {1, "proctree.StartDetached: no console at all"},
	"tui/html.go":                         {1, "xdg-open and open, neither of which Windows has: an opener for Windows needs NoWindow when it is a console program, as cmd is"},
	"tui/pluginrun.go":                    {1, "proctree.StartTree, which does as NoWindow"},
}

// plainCommands are the calls of os/exec's Command and CommandContext in src that are no argument of
// proctree.NoWindow.
func plainCommands(rel string, src []byte) (int, error) {
	f, err := parser.ParseFile(token.NewFileSet(), rel, src, 0)
	if err != nil {
		return 0, err
	}
	local := ""
	for _, imp := range f.Imports {
		if imp.Path.Value == `"os/exec"` {
			if local = "exec"; imp.Name != nil {
				local = imp.Name.Name
			}
		}
	}
	if local == "" {
		return 0, nil
	}
	isCall := func(n ast.Node, pkg string, names ...string) (*ast.CallExpr, bool) {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return nil, false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return nil, false
		}
		x, ok := sel.X.(*ast.Ident)
		if !ok || x.Name != pkg {
			return nil, false
		}
		for _, name := range names {
			if sel.Sel.Name == name {
				return call, true
			}
		}
		return nil, false
	}
	quiet, plain := map[ast.Node]bool{}, 0
	ast.Inspect(f, func(n ast.Node) bool {
		if call, ok := isCall(n, "proctree", "NoWindow"); ok && len(call.Args) == 1 {
			quiet[call.Args[0]] = true
		}
		if call, ok := isCall(n, local, "Command", "CommandContext"); ok && !quiet[call] {
			plain++
		}
		return true
	})
	return plain, nil
}

func TestNoProgramOpensAWindow(t *testing.T) {
	root := moduleRoot(t)
	found := map[string]int{}
	// the whole tree, autocode's module with it
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name := d.Name(); d.IsDir() && path != root && (strings.HasPrefix(name, ".") || name == "testdata" || name == "vendor" || name == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		n, err := plainCommands(rel, src)
		if n > 0 {
			found[rel] = n
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var wrong []string
	for rel, n := range found {
		if n != shownElsewhere[rel].n {
			wrong = append(wrong, rel)
		}
	}
	for rel := range shownElsewhere {
		if found[rel] == 0 {
			wrong = append(wrong, rel)
		}
	}
	sort.Strings(wrong)
	for _, rel := range wrong {
		t.Errorf("%s makes %d commands outside proctree.NoWindow, and %d are listed: on Windows each would open a console window. "+
			"Make it inside NoWindow, or list it with why it opens none", rel, found[rel], shownElsewhere[rel].n)
	}
}

// TestThePlainCommandsAreSeen: what the guard counts, and what it lets by.
func TestThePlainCommandsAreSeen(t *testing.T) {
	for src, want := range map[string]int{
		"package p\nimport \"os/exec\"\nvar c = exec.Command(\"a\")\n":                                            1,
		"package p\nimport \"os/exec\"\nvar c = proctree.NoWindow(exec.Command(\"a\"))\n":                         0,
		"package p\nimport \"os/exec\"\nvar o, _ = exec.CommandContext(nil, \"a\").Output()\n":                    1,
		"package p\nimport run \"os/exec\"\nvar c = run.Command(\"a\")\n":                                         1,
		"package p\nvar c = exec.Command(\"a\")\n":                                                                0,
		"package p\nimport \"os/exec\"\nvar c, d = proctree.NoWindow(exec.Command(\"a\")), exec.Command(\"b\")\n": 1,
	} {
		if got, err := plainCommands("p.go", []byte(src)); err != nil || got != want {
			t.Errorf("%q: %d plain commands (%v), want %d", src, got, err, want)
		}
	}
}
