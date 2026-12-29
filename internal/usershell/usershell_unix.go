//go:build linux || darwin

package usershell

import "github.com/yongjohnlee80/autodoc/internal/procenv"

// commands is /bin/sh: a command line is POSIX sh's on every Unix.
func commands(procenv.Env) Shell { return Shell{Program: "/bin/sh", kind: posix} }

// interactive is the user's $SHELL, else /bin/sh.
func interactive(env procenv.Env) []string {
	if sh := env.Get("SHELL"); sh != "" {
		return []string{sh}
	}
	return []string{"/bin/sh"}
}

// commandWords is line's words as /bin/sh reads them.
func commandWords(line string) []Word { return POSIXWords(line) }

// commandFirst is line's first simple command as /bin/sh reads it.
func commandFirst(line string) (string, bool) { return POSIXFirstCommand(line) }

// commandSimple is line's words, and whether they reach its program as written, as /bin/sh reads it.
func commandSimple(line string) ([]Word, bool) { return simple(line, POSIXFirstCommand, POSIXWords) }
