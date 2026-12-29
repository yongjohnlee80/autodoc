package usershell

import "strings"

// Word is one word of a command line as its shell splits it before expanding anything: Text with
// its quotes and escapes taken out, and Bare, how many of its leading bytes stood unquoted (a
// NAME=value assignment needs its NAME= so).
type Word struct {
	Text string
	Bare int
}

// Assignment reports whether w is a NAME=value assignment: its NAME= unquoted, as a POSIX shell
// requires, whatever quoting its value has.
func (w Word) Assignment() bool {
	i := strings.IndexByte(w.Text, '=')
	if i <= 0 || i >= w.Bare {
		return false
	}
	for j, c := range w.Text[:i] {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || j > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// Words is line's words as the shell this OS runs command lines in (Commands) reads them:
// /bin/sh's on Unix, PowerShell's on Windows, whichever PowerShell is installed (both read words
// alike). Nothing is expanded or evaluated.
func Words(line string) []Word { return commandWords(line) }

// Words is line's words as s reads them (Words).
func (s Shell) Words(line string) []Word {
	if s.kind == powershell || s.kind == winps {
		return powerShellWords(line)
	}
	return POSIXWords(line)
}

// POSIXWords is line's words as a POSIX shell splits them before expanding them, whatever the OS:
// for text AutoDoc reads itself by those rules (env -S's string, a profile's NAME=value field).
// Blanks between words, '…' literal, "…" with \ escaping $ ` " \ and a newline, and \ outside
// quotes escaping the next byte. Expansions are left as written, and an unterminated quote runs to
// the end.
func POSIXWords(line string) []Word {
	w := newWords()
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case ' ', '\t', '\n':
			w.end()
		case '\'':
			w.quoted()
			j := strings.IndexByte(line[i+1:], '\'')
			if j < 0 {
				j = len(line) - i - 1
			}
			w.b.WriteString(line[i+1 : i+1+j])
			i += j + 1
		case '"':
			w.quoted()
			for i++; i < len(line) && line[i] != '"'; i++ {
				if line[i] == '\\' && i+1 < len(line) && strings.IndexByte("$`\"\\\n", line[i+1]) >= 0 {
					i++
					if line[i] == '\n' {
						continue
					}
				}
				w.b.WriteByte(line[i])
			}
		case '\\':
			w.quoted()
			if i+1 < len(line) {
				i++
				if line[i] != '\n' {
					w.b.WriteByte(line[i])
				}
			}
		default:
			w.in = true
			w.b.WriteByte(c)
		}
	}
	w.end()
	return w.out
}

// powerShellWords is line's words as PowerShell splits a command's before expanding them: blanks
// between words; '…' literal, ” in it a quote; "…" with ` escaping the next character and "" in it
// a quote; ` outside quotes escaping the next character, and so a ` ending a line joining it to the
// next (inside quotes, the newline stays the string's). A backslash is a character like any other
// (a Windows path's separator). An operator outside quotes is a word of its own, blanks or none
// around it: the call operator & (&claude is & and claude), ; | && ||. Expansions are left as
// written, and an unterminated quote runs to the end.
func powerShellWords(line string) []Word {
	w := newWords()
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case ' ', '\t', '\n', '\r':
			w.end()
		case '\'':
			w.quoted()
			for i++; i < len(line); i++ {
				if line[i] == '\'' {
					if i+1 < len(line) && line[i+1] == '\'' {
						i++
						w.b.WriteByte('\'')
						continue
					}
					break
				}
				w.b.WriteByte(line[i])
			}
		case '"':
			w.quoted()
			for i++; i < len(line); i++ {
				if line[i] == '`' && i+1 < len(line) {
					i++
					w.b.WriteByte(line[i])
					continue
				}
				if line[i] == '"' {
					if i+1 < len(line) && line[i+1] == '"' {
						i++
						w.b.WriteByte('"')
						continue
					}
					break
				}
				w.b.WriteByte(line[i])
			}
		case '`':
			w.quoted()
			if i+1 < len(line) {
				i++
				if line[i] != '\n' {
					w.b.WriteByte(line[i])
				}
			}
		case '&', ';', '|':
			w.end()
			op := line[i : i+1]
			if c != ';' && i+1 < len(line) && line[i+1] == c {
				op = line[i : i+2] // && or ||
				i++
			}
			w.out = append(w.out, Word{Text: op, Bare: len(op)})
		default:
			w.in = true
			w.b.WriteByte(c)
		}
	}
	w.end()
	return w.out
}

// words collects a line's words as a splitter reads them.
type words struct {
	out  []Word
	b    strings.Builder
	in   bool
	bare int
}

func newWords() *words { return &words{bare: -1} }

// quoted marks a quote or an escape: the word's bare prefix ends here.
func (w *words) quoted() {
	w.in = true
	if w.bare < 0 {
		w.bare = w.b.Len()
	}
}

// end ends the word under way, if any.
func (w *words) end() {
	if !w.in {
		return
	}
	if w.bare < 0 {
		w.bare = w.b.Len()
	}
	w.out = append(w.out, Word{Text: w.b.String(), Bare: w.bare})
	w.b.Reset()
	w.in, w.bare = false, -1
}

// FirstCommand is line's first simple command as the shell this OS runs command lines in reads it
// (Commands): line up to the first thing outside quotes that ends a simple command or begins
// another, and whether line is that command and nothing more. Nothing is expanded or evaluated.
func FirstCommand(line string) (first string, whole bool) { return commandFirst(line) }

// FirstCommand is line's first simple command as s reads it (FirstCommand).
func (s Shell) FirstCommand(line string) (first string, whole bool) {
	if s.kind == powershell || s.kind == winps {
		return powerShellFirstCommand(line)
	}
	return POSIXFirstCommand(line)
}

// POSIXFirstCommand is line's first simple command as a POSIX shell reads it, whatever the OS: line
// up to the first of these outside quotes: ; | & a newline, a group's ( or ), or a comment's # at
// a word's start. An & after > or < is a redirection's (2>&1) and ends nothing; `&>` is sh's
// "in the background, then redirect", and ends the command. Redirections and $variables stay in
// the command. `$(…)` holds a ( and so ends it: a line with one is not read as one command.
func POSIXFirstCommand(line string) (first string, whole bool) {
	start := true // at a word's start
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case ' ', '\t':
			start = true
			continue
		case '\n', ';', '|', '(', ')':
			return endsAt(line, i)
		case '&':
			if i == 0 || (line[i-1] != '>' && line[i-1] != '<') {
				return endsAt(line, i)
			}
		case '#':
			if start {
				return endsAt(line, i)
			}
		case '\'':
			j := strings.IndexByte(line[i+1:], '\'')
			if j < 0 {
				return line, true
			}
			i += j + 1
		case '"':
			for i++; i < len(line) && line[i] != '"'; i++ {
				if line[i] == '\\' && i+1 < len(line) {
					i++
				}
			}
		case '\\':
			i++
		}
		start = false
	}
	return line, true
}

// powerShellFirstCommand is line's first simple command as PowerShell reads it: line up to the
// first of these outside quotes: ; | & a newline, a group's ( ) { }, or a comment's # at a word's
// start. The & that begins the command is the call operator, and part of it.
func powerShellFirstCommand(line string) (first string, whole bool) {
	start, begun := true, false // at a word's start; past the command's first character
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case ' ', '\t', '\r':
			start = true
			continue
		case '\n', ';', '|', '(', ')', '{', '}':
			return endsAt(line, i)
		case '&':
			if begun {
				return endsAt(line, i)
			}
			begun, start = true, true // the call operator: the program's word follows
			continue
		case '#':
			if start {
				return endsAt(line, i)
			}
		case '\'':
			for i++; i < len(line); i++ {
				if line[i] == '\'' {
					if i+1 < len(line) && line[i+1] == '\'' {
						i++
						continue
					}
					break
				}
			}
		case '"':
			for i++; i < len(line); i++ {
				if line[i] == '`' && i+1 < len(line) {
					i++
					continue
				}
				if line[i] == '"' {
					if i+1 < len(line) && line[i+1] == '"' {
						i++
						continue
					}
					break
				}
			}
		case '`':
			i++
		}
		start, begun = false, true
	}
	return line, true
}

// endsAt is line's first simple command when something at i ends it: line before i, less the
// blanks at its end, and never the whole line.
func endsAt(line string, i int) (string, bool) {
	return strings.TrimRight(line[:i], " \t\r"), false
}
