package usershell

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
)

// bindTree is a folder of folders that stand as a PATH's, each holding the files named: a file's
// text is its own path, so a test can tell which one was found.
func bindTree(t *testing.T, folders map[string][]string) string {
	t.Helper()
	root := t.TempDir()
	for folder, files := range folders {
		dir := filepath.Join(root, folder)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range files {
			path := filepath.Join(dir, name)
			if strings.HasSuffix(name, "/") { // a folder of that name, which is no program
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.WriteFile(path, []byte(path), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

// TestAPowerShellLineIsBoundToTheProgramTheOSFinds: PowerShell takes a script of its own
// (name.ps1) before any program PATHEXT names, folder by folder, so the file it starts for a bare
// name can be another than the one a probe finds as the OS finds a program; npm installs an agent
// CLI as both, side by side. Bind finds the program once and names it by its path in the line, so
// that what a probe is told is what is started:
//
//   - the first folder of PATH that holds a program of the name gives it, in PATHEXT's order,
//     whether or not a script of the name stands beside it;
//   - a folder that holds the script alone, before any that holds a program, is refused;
//   - a name that is no file on PATH is refused;
//   - a path with no extension is found so in its own folder, and one that names its file is left
//     as written, unless that file is a script;
//   - the rest of the line stays as written, byte for byte.
func TestAPowerShellLineIsBoundToTheProgramTheOSFinds(t *testing.T) {
	root := bindTree(t, map[string][]string{
		"script":      {"opencode.ps1"},
		"npm":         {"opencode", "opencode.cmd", "opencode.ps1"}, // as npm installs it: a /bin/sh script too
		"native":      {"opencode.exe", "opencode.cmd"},
		"empty":       {},
		"bare":        {"opencode"},           // no extension: no program to Windows
		"folder":      {"opencode.cmd/"},      // a folder of the program's name
		"it's here":   {"opencode.cmd"},       // an apostrophe and a space in the folder's name
		"work":        {"opencode.cmd"},       // the agent's own folder, which no empty PATH entry stands for
		"work/tools":  {"opencode.cmd"},       // reached by a PATH entry that is no absolute path
		"work/script": {"opencode.ps1"},       // and a script reached the same way
		"other":       {"agent.cmd", "x.ps1"}, // nothing of this name
	})
	at := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	work := at("work")
	path := func(folders ...string) string {
		var list []string
		for _, f := range folders {
			if strings.HasPrefix(f, "rel:") {
				list = append(list, strings.TrimPrefix(f, "rel:"))
				continue
			}
			list = append(list, at(f))
		}
		return strings.Join(list, string(os.PathListSeparator))
	}
	q := quotePowerShell
	type row struct {
		name    string
		path    string
		pathext string // "" for Windows' own
		line    string
		bound   string // "" when the line is refused
		program string
		err     error
	}
	rows := []row{
		{name: "a script and a program side by side: the program", path: path("npm"), line: "opencode --model x",
			bound: "& " + q(at("npm", "opencode.cmd")) + " --model x", program: at("npm", "opencode.cmd")},
		{name: "PATHEXT's order among programs", path: path("native"), line: "opencode",
			bound: "& " + q(at("native", "opencode.exe")), program: at("native", "opencode.exe")},
		{name: "PATHEXT as the agent has it", path: path("native"), pathext: ".CMD;.EXE", line: "opencode",
			bound: "& " + q(at("native", "opencode.cmd")), program: at("native", "opencode.cmd")},
		{name: "an extension PATHEXT writes with no dot, or in upper case", path: path("native"), pathext: "EXE;.CMD", line: "opencode",
			bound: "& " + q(at("native", "opencode.exe")), program: at("native", "opencode.exe")},
		{name: "a PATHEXT that names scripts makes none a program", path: path("npm"), pathext: ".PS1;.CMD", line: "opencode",
			bound: "& " + q(at("npm", "opencode.cmd")), program: at("npm", "opencode.cmd")},
		{name: "nor a script alone, which is refused all the same", path: path("script", "native"), pathext: ".PS1;.EXE", line: "opencode", err: ErrScript},
		{name: "the first folder that holds one", path: path("empty", "other", "native", "npm"), line: "opencode",
			bound: "& " + q(at("native", "opencode.exe")), program: at("native", "opencode.exe")},
		{name: "a script alone before any program: refused", path: path("script", "native"), line: "opencode --model x", err: ErrScript},
		{name: "a script alone after a program: not reached", path: path("native", "script"), line: "opencode",
			bound: "& " + q(at("native", "opencode.exe")), program: at("native", "opencode.exe")},
		{name: "a file with no extension is no program", path: path("bare", "npm"), line: "opencode",
			bound: "& " + q(at("npm", "opencode.cmd")), program: at("npm", "opencode.cmd")},
		{name: "nor is a folder of the program's name", path: path("folder", "npm"), line: "opencode",
			bound: "& " + q(at("npm", "opencode.cmd")), program: at("npm", "opencode.cmd")},
		{name: "no file of the name on PATH: refused", path: path("empty", "other", "bare"), line: "opencode", err: ErrNoProgram},
		{name: "an empty PATH: refused", path: "", line: "opencode", err: ErrNoProgram},
		{name: "an empty entry of PATH is no folder, the agent's least of all", path: string(os.PathListSeparator) + path("npm"), line: "opencode",
			bound: "& " + q(at("npm", "opencode.cmd")), program: at("npm", "opencode.cmd")},
		{name: "a PATH entry that is no absolute path, from the agent's folder", path: path("rel:tools"), line: "opencode",
			bound: "& " + q(at("work", "tools", "opencode.cmd")), program: at("work", "tools", "opencode.cmd")},
		{name: "a script reached the same way: refused", path: path("rel:script", "native"), line: "opencode", err: ErrScript},
		{name: "a folder's name with an apostrophe and a space", path: path("it's here"), line: "opencode -c",
			bound: "& " + q(at("it's here", "opencode.cmd")) + " -c", program: at("it's here", "opencode.cmd")},
		{name: "the call operator and blanks before it", path: path("npm"), line: " \t&  opencode  --dir 'a b' ",
			bound: "& " + q(at("npm", "opencode.cmd")) + "  --dir 'a b' ", program: at("npm", "opencode.cmd")},
		{name: "the name in quotes", path: path("npm"), line: "& 'opencode' \"x y\"",
			bound: "& " + q(at("npm", "opencode.cmd")) + " \"x y\"", program: at("npm", "opencode.cmd")},
		{name: "a name with its extension: that file, the first on PATH", path: path("script", "npm", "native"), line: "opencode.cmd x",
			bound: "& " + q(at("npm", "opencode.cmd")) + " x", program: at("npm", "opencode.cmd")},
		{name: "a script by its name: refused", path: path("native", "script"), line: "opencode.ps1", err: ErrScript},
		{name: "a path with no extension: the program in that folder", path: path("native"), line: "& " + q(at("npm", "opencode")) + " x",
			bound: "& " + q(at("npm", "opencode.cmd")) + " x", program: at("npm", "opencode.cmd")},
		{name: "a path with no extension to a script alone: refused", path: path("native"), line: "& " + q(at("script", "opencode")), err: ErrScript},
		{name: "a path with no extension to nothing: refused", path: path("native"), line: "& " + q(at("empty", "opencode")), err: ErrNoProgram},
		{name: "a path from the agent's folder", path: path("native"), line: "tools/opencode --x",
			bound: "& " + q(at("work", "tools", "opencode.cmd")) + " --x", program: at("work", "tools", "opencode.cmd")},
		{name: "a path that names its file: left as written", path: path("npm"), line: "& " + q(at("native", "opencode.cmd")) + " x",
			bound: "& " + q(at("native", "opencode.cmd")) + " x"},
		{name: "a path that names a script: refused", path: path("npm"), line: "& " + q(at("npm", "opencode.ps1")), err: ErrScript},
	}
	for _, k := range []kind{powershell, winps} {
		s := Shell{Program: "powershell", kind: k}
		for _, r := range rows {
			env := procenv.Env{"PATH=" + r.path}
			if r.pathext != "" {
				env = append(env, "PATHEXT="+r.pathext)
			}
			if !psPlain(r.line) {
				t.Fatalf("%s: the line %q is not one of PowerShell's plain ones, so it shows nothing here", r.name, r.line)
			}
			bound, program, err := s.Bind(r.line, env, work)
			if r.err != nil {
				if !errors.Is(err, r.err) || bound != "" || program != "" {
					t.Errorf("%s: %q is bound to %q (program %q), %v; want it refused: %v", r.name, r.line, bound, program, err, r.err)
				}
				continue
			}
			if err != nil || bound != r.bound || program != r.program {
				t.Errorf("%s: %q is bound to %q (program %q), %v; want %q (program %q)", r.name, r.line, bound, program, err, r.bound, r.program)
			}
		}
	}
}

// TestALineThatIsNotPowerShellsPlainOneIsNotBound: Bind binds only a line PowerShell reads as its
// words as written (psPlain), and only for PowerShell: any other is left as it is, with no program
// told, since nothing is told of such a line either.
func TestALineThatIsNotPowerShellsPlainOneIsNotBound(t *testing.T) {
	root := bindTree(t, map[string][]string{"script": {"opencode.ps1"}, "npm": {"opencode.cmd", "opencode.ps1"}})
	env := procenv.Env{"PATH=" + filepath.Join(root, "script") + string(os.PathListSeparator) + filepath.Join(root, "npm")}
	for _, line := range []string{"opencode --model $m", "opencode; exit", "opencode | Out-Null", "opencode `", "$x = 1", "", "   ", "& "} {
		for _, k := range []kind{powershell, winps} {
			bound, program, err := (Shell{Program: "powershell", kind: k}).Bind(line, env, root)
			if err != nil || bound != line || program != "" {
				t.Errorf("PowerShell, the line %q: bound to %q (program %q), %v; want it left as it is", line, bound, program, err)
			}
		}
	}
	// /bin/sh finds a name as the OS does: nothing to bind, whatever stands on PATH
	for _, line := range []string{"opencode --model x", "opencode.ps1", "./opencode"} {
		bound, program, err := (Shell{Program: "/bin/sh", kind: posix}).Bind(line, env, root)
		if err != nil || bound != line || program != "" {
			t.Errorf("/bin/sh, the line %q: bound to %q (program %q), %v; want it left as it is", line, bound, program, err)
		}
	}
}
