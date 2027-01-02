package tuiaudit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// NOTHING IS TYPED INTO AN AGENT (docs/decisions/crew.md#nothing-is-typed-into-an-agent): an agent's
// terminal may be showing a question that a paste or an Enter answers. So AutoDoc's code writes into no
// terminal at all, but for what a person types there, which golib's terminal passes on itself.

// sessionWrites are the only things that a session's own process writes to, and where it takes up a
// terminal's way in (in). A program is written to by its queue alone (terminal.go p.Write), which is fed from the
// window its user types in (host.go t.in) and by the terminal's answers to its program (terminal.go t.in).
var sessionWrites = []string{
	"host.go c.Write",       // a window's connection
	"host.go t.in",          // what the window's user types
	"journal.go f.Write",    // the session's record
	"sender.go s.in",        // not a terminal's: whose turn it is
	"sender.go w.Write",     // a window's connection
	"start.go c.Write",      // the host's own connection, as it starts
	"terminal.go p.Write",   // the program
	"terminal.go scr.Write", // the screen that is kept of it
	"terminal.go t.in",
	"window.go conn.Write", // the host's connection
}

// TestNothingWritesIntoATerminal: no product code calls, or takes as a value, what golib's terminal offers to
// type with (SendText, SendPaste, SendBracketedPaste), and a session's process writes to sessionWrites alone.
// A new one is a decision to take, not a line to add here.
func TestNothingWritesIntoATerminal(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	var written []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); path != root && (strings.HasPrefix(n, ".") || n == "testdata" || n == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		typed, writes := terminalWrites(f)
		for _, at := range typed {
			t.Errorf("%s types into a terminal: an agent's may be showing a question", fset.Position(at))
		}
		if dir, file := filepath.Split(filepath.ToSlash(rel)); dir == "internal/sessionhost/" {
			for _, what := range writes {
				written = append(written, file+" "+what)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(written)
	if written = slices.Compact(written); !slices.Equal(written, sessionWrites) {
		t.Errorf("a session's process writes to %q, want %q alone", written, sessionWrites)
	}
}

// terminalWrites is where f types into a golib terminal, and what it writes to: each x of an x.Write, and each
// x.in, by the last names of x.
//
// NOTE: by name, as a parser has no types. SendText is also the agents' own, which mails: that one takes an
// agent, a text and a callback, three arguments where a terminal's takes one or two.
func terminalWrites(f *ast.File) (typed []token.Pos, writes []string) {
	mails := map[*ast.SelectorExpr]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			if s, ok := n.Fun.(*ast.SelectorExpr); ok {
				mails[s] = s.Sel.Name == "SendText" && len(n.Args) == 3
			}
		case *ast.SelectorExpr:
			switch n.Sel.Name {
			case "SendPaste", "SendBracketedPaste":
				typed = append(typed, n.Pos())
			case "SendText":
				if !mails[n] {
					typed = append(typed, n.Pos())
				}
			case "Write", "in":
				writes = append(writes, lastName(n.X)+"."+n.Sel.Name)
			}
		}
		return true
	})
	return typed, writes
}

func lastName(x ast.Expr) string {
	switch x := x.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	}
	return "?"
}

// TestTheTerminalGuardSeesEveryWay: the guard finds a terminal typed into by a tab's id or its own, a method
// taken as a value, and each way to a session's program, by whatever name; and lets the agents' mail pass.
func TestTheTerminalGuardSeesEveryWay(t *testing.T) {
	src := "package p\n" +
		"func f(panel, term, agents any) {\n" +
		"\tpanel.SendText(id, \"\\r\")\n" +
		"\tterm.SendText(\"\\r\")\n" +
		"\tpanel.SendBracketedPaste(id, text)\n" +
		"\tterm.SendPaste(text)\n" +
		"\tpress := panel.SendText\n" +
		"\tagents.SendText(ref, text, done)\n" +
		"\tt.in.add(b)\n" +
		"\tq := terminal().in\n" +
		"\th.program.Write(b)\n" +
		"}\n"
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	if typed, writes := terminalWrites(f); len(typed) != 5 || !slices.Equal(writes, []string{"t.in", "?.in", "program.Write"}) {
		t.Fatalf("the guard found %d of five ways, and written to %q", len(typed), writes)
	}
}
