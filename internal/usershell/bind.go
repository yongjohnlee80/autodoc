package usershell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
)

// ErrScript is a PowerShell command line whose program PowerShell would start as a script of its
// own (a .ps1), which Bind refuses.
var ErrScript = errors.New("its program is a PowerShell script, not a program")

// ErrNoProgram is a PowerShell command line whose program is no file that is there: no folder of
// PATH holds one of the name, or the folder its path names holds none.
var ErrNoProgram = errors.New("its program is not found")

// ErrPartPath is a PowerShell command line whose program is a path from a drive's root or from a
// drive's own current folder (\tools\opencode, C:opencode): which file that is depends on the
// drive PowerShell stands on, which is not known where the line is read.
var ErrPartPath = errors.New("its program's path names no drive, or no folder on its drive: write the path in full")

// Bind is line with its program named by the path of the one file that is started, and that path:
// what a host tells a probe of the program, so that what is asked about is what is started.
//
// /bin/sh finds a bare name as the OS does, so its line is left as it is (program ""). PowerShell
// does not: of the files a name can stand for it takes a script of its own first, name.ps1, before
// any program PATHEXT names, in each folder of PATH in turn. A probe that finds the program as the
// OS does (os/exec's lookup: PATHEXT alone) can then be asking another file than the one
// PowerShell starts, and an agent CLI installed by npm is exactly so: opencode.ps1, opencode.cmd
// and a script for /bin/sh stand side by side. So for PowerShell, and for a line written in its
// plain characters (psPlain; any other is left as it is, program ""):
//
//   - A bare name is looked for in PATH's folders in turn, in env, a folder that is no absolute path
//     taken from dir. The first folder that holds a program of that name (PATHEXT's extensions, in
//     their order) gives it, whether or not a script of the name stands beside it: the two are one
//     installation's, and the program is the one a probe can ask. A folder that holds the script
//     alone, before any that holds a program, is refused (ErrScript): PowerShell would start a
//     file that nothing here can ask about or hand an option as a program is handed one.
//   - A path with no extension is found the same way in its own folder, one that is not absolute
//     taken from dir (the agent's folder, where its process starts).
//   - A name or a path that ends .ps1 is refused (ErrScript). One with an extension PATHEXT names
//     is the file itself: a bare one is found on PATH by that name, a path is left as written.
//   - A path from a drive's root, or from a drive's own current folder, is refused (ErrPartPath).
//
// The line bound is `& '<path>'` and the rest of line as it was written, byte for byte.
func (s Shell) Bind(line string, env procenv.Env, dir string) (bound, program string, err error) {
	if (s.kind != powershell && s.kind != winps) || !psPlain(line) {
		return line, "", nil
	}
	start, end := psProgramSpan(line)
	words := powerShellWords(line[start:end])
	if len(words) != 1 {
		return line, "", nil
	}
	target, err := psFinds(words[0].Text, env, dir)
	if err != nil {
		return "", "", err
	}
	if target == "" {
		return line, "", nil
	}
	return "& " + quotePowerShell(target) + line[end:], target, nil
}

// psProgramSpan is where the program's word stands in a plain PowerShell line: past the blanks and
// the call operator before it, to the blank after it.
func psProgramSpan(line string) (start, end int) {
	i := 0
	for i < len(line) && psBlank(line[i]) {
		i++
	}
	if i < len(line) && line[i] == '&' {
		for i++; i < len(line) && psBlank(line[i]); i++ {
		}
	}
	n, _ := psPlainWord(line[i:])
	return i, i + n
}

// psFinds is the file PowerShell's line is bound to for the program word names (Bind): "" when the
// word is a path that names its file, extension and all.
func psFinds(word string, env procenv.Env, dir string) (string, error) {
	exts := psPathExts(env)
	base := filepath.Base(word)
	ext := strings.ToLower(filepath.Ext(base))
	named := ext != "" && (ext == ".ps1" || slices.Contains(exts, ext))
	if filepath.Base(word) != word || filepath.VolumeName(word) != "" { // a path
		full := word
		if !filepath.IsAbs(full) {
			if filepath.VolumeName(full) != "" || os.IsPathSeparator(full[0]) {
				return "", fmt.Errorf("%w: %s", ErrPartPath, word)
			}
			full = filepath.Join(dir, full)
		}
		switch {
		case ext == ".ps1":
			return "", fmt.Errorf("%w: %s", ErrScript, full)
		case named:
			return "", nil // the file itself, as written
		}
		return psFindsIn(filepath.Dir(full), base, exts, true)
	}
	for _, folder := range filepath.SplitList(env.Get("PATH")) {
		if folder == "" {
			continue
		}
		if !filepath.IsAbs(folder) {
			folder = filepath.Join(dir, folder)
		}
		if named {
			if path := filepath.Join(folder, word); isFile(path) {
				if ext == ".ps1" {
					return "", fmt.Errorf("%w: %s", ErrScript, path)
				}
				return path, nil
			}
			continue
		}
		path, err := psFindsIn(folder, word, exts, false)
		if err != nil || path != "" {
			return path, err
		}
	}
	return "", fmt.Errorf("%w on its PATH: %s", ErrNoProgram, word)
}

// psFindsIn is the program name stands for in folder: the first of PATHEXT's extensions that is a
// file there; ErrScript when the folder holds a script of that name and no program; and when it
// holds neither, "" for a folder of PATH (the next one is asked) and ErrNoProgram for the folder a
// path names (must).
func psFindsIn(folder, name string, exts []string, must bool) (string, error) {
	for _, ext := range exts {
		if path := filepath.Join(folder, name+ext); isFile(path) {
			return path, nil
		}
	}
	if script := filepath.Join(folder, name+".ps1"); isFile(script) {
		return "", fmt.Errorf("%w: %s", ErrScript, script)
	}
	if must {
		return "", fmt.Errorf("%w at %s, with none of PATHEXT's extensions", ErrNoProgram, filepath.Join(folder, name))
	}
	return "", nil
}

// psPathExts are the extensions a program is found with, from env's PATHEXT (Windows' default when
// it is empty or not set), lowercased, each with its leading dot. A PATHEXT that names PowerShell's
// own scripts (.PS1, as some users add) makes none of them a program: a script is run by
// PowerShell itself, takes its arguments another way, and can be asked nothing by a probe.
func psPathExts(env procenv.Env) []string {
	x := env.Get("PATHEXT")
	if x == "" {
		x = ".COM;.EXE;.BAT;.CMD"
	}
	var out []string
	for ext := range strings.SplitSeq(strings.ToLower(x), ";") {
		if ext == "" {
			continue
		}
		if ext[0] != '.' {
			ext = "." + ext
		}
		if ext == ".ps1" {
			continue
		}
		out = append(out, ext)
	}
	return out
}

// isFile is whether path is a file that is there (no folder).
func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}
