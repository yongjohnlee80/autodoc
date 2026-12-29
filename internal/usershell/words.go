package usershell

import (
	"slices"
	"strings"
	"unicode"
)

// Word is one word of a command line as its shell splits it before expanding anything: Text with
// its quotes and escapes taken out; Bare, how many of its leading bytes stood unquoted (a
// NAME=value assignment needs its NAME= so); and Expands, whether the shell would change it before
// a program gets it. A POSIX shell expands a $ or a ` outside single quotes and unescaped, and a
// pattern's * ? [ or a { outside quotes; PowerShell a $ outside single quotes and unescaped, an @
// that begins a word (a splat), a comma outside quotes (a native program is given the word as
// written, a command of PowerShell's own, a script or a function, a list: which of the two a name
// is, is not known here) and an escape that makes another character (`n, `u{…}); and it takes the
// stop-parsing token for itself, a word whose value is --% however it is quoted, after which the
// rest is the program's as written. Such a word may reach the program as no word or as several,
// or change what the words after it are, so it is not the word read here.
type Word struct {
	Text    string
	Bare    int
	Expands bool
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
// quotes escaping the next byte. Expansions are left as written: a command substitution outside
// quotes, $(…) or its older `…`, is one piece of its word, blanks and all
// (`KEY=$(pass show key) claude` is two words). An unterminated quote runs to the end.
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
				} else if line[i] == '$' || line[i] == '`' {
					w.expands = true
				}
				w.b.WriteByte(line[i])
			}
		case '\\':
			if i+1 < len(line) && line[i+1] == '\n' {
				i++ // a line continuation: gone before the words are split, so it begins and ends none
				continue
			}
			w.quoted()
			if i+1 < len(line) {
				i++
				w.b.WriteByte(line[i])
			}
		default:
			if c == '$' && i+1 < len(line) && line[i+1] == '(' { // a command substitution: one piece, blanks and all
				j := closingParen(line, i+1)
				if j < 0 {
					j = len(line) - 1 // left open: to the end
				}
				w.in, w.expands = true, true
				w.b.WriteString(line[i : j+1])
				i = j
				continue
			}
			if c == '`' { // and its older spelling
				j := len(line) - 1
				if k := strings.IndexByte(line[i+1:], '`'); k >= 0 {
					j = i + 1 + k
				}
				w.in, w.expands = true, true
				w.b.WriteString(line[i : j+1])
				i = j
				continue
			}
			if strings.IndexByte("$*?[{", c) >= 0 {
				w.expands = true
			}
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
	line = strings.Map(psChar, line) // its other blanks, dashes and quotes, as it reads them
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
					if psEscapes(line[i]) {
						w.expands = true // in quotes too
					}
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
				if line[i] == '$' {
					w.expands = true
				}
				w.b.WriteByte(line[i])
			}
		case '`':
			if n := continuation(line, i); n > 0 {
				i += n // a line continuation: gone before the words are split, so it begins and ends none
				continue
			}
			w.quoted()
			if i+1 < len(line) {
				i++
				if psEscapes(line[i]) {
					w.expands = true
				}
				w.b.WriteByte(line[i])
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
			if c == '$' || c == ',' || (c == '@' && !w.in) { // a comma makes a list for a command of PowerShell's own
				w.expands = true
			}
			w.in = true
			w.b.WriteByte(c)
		}
	}
	w.end()
	for k := range w.out {
		if w.out[k].Text == psStopParsing { // by its value, however it is quoted
			w.out[k].Expands = true
		}
	}
	return w.out
}

// words collects a line's words as a splitter reads them.
type words struct {
	out     []Word
	b       strings.Builder
	in      bool
	bare    int
	expands bool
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
	w.out = append(w.out, Word{Text: w.b.String(), Bare: w.bare, Expands: w.expands})
	w.b.Reset()
	w.in, w.bare, w.expands = false, -1, false
}

// FirstCommand is the words of line's first simple command, as the shell this OS runs command
// lines in reads it (Commands): line up to the first thing outside quotes that is no word of that
// command (what ends it, what begins another, a redirection), and whether line is those words and
// nothing more. A line that ends inside a quote, or on an escape with nothing after it, is not:
// what a host writes after the line would be taken into its last word. Nor is a PowerShell line
// that holds one of PowerShell's other blanks, dashes or quotes (psAmbiguous). A line continuation
// (\ and a newline; PowerShell's ` and a newline) is gone before the line is read, so it changes
// nothing of where a word, or a comment, may begin. Nothing is expanded or evaluated. For
// PowerShell this names a line's command and no more: whether text written after a line reaches
// its program is Simple's to say, which reads far fewer lines as plain (psPlain).
func FirstCommand(line string) (first string, whole bool) { return commandFirst(line) }

// FirstCommand is line's first simple command as s reads it (FirstCommand).
func (s Shell) FirstCommand(line string) (first string, whole bool) {
	if s.kind == powershell || s.kind == winps {
		return powerShellFirstCommand(line)
	}
	return POSIXFirstCommand(line)
}

// POSIXFirstCommand is the words of line's first simple command as a POSIX shell reads it,
// whatever the OS: line up to the first of these outside quotes: ; | & a newline, a group's ( or
// ), a redirection's < or >, or a comment's # at a word's start. A redirection ends them because
// what follows it is a file's name, not a word the program is given (`cmd > --flag`); the digit
// before one (2>) is left as a word. $variables stay, and so does a command substitution, $(…) or
// `…`: it is part of the word it stands in, whatever it holds. A group's ( still ends them: a line
// with one is not read as a command's words alone.
func POSIXFirstCommand(line string) (first string, whole bool) {
	start := true // at a word's start
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case ' ', '\t':
			start = true
			continue
		case '\n', ';', '|', '&', '(', ')', '<', '>':
			return endsAt(line, i)
		case '#':
			if start {
				return endsAt(line, i)
			}
		case '\'':
			j := strings.IndexByte(line[i+1:], '\'')
			if j < 0 {
				return line, false // left open: what is written after the line would be inside it
			}
			i += j + 1
		case '"':
			for i++; i < len(line) && line[i] != '"'; i++ {
				if line[i] == '\\' && i+1 < len(line) {
					i++
				}
			}
			if i >= len(line) {
				return line, false // left open
			}
		case '\\':
			if i+1 >= len(line) {
				return line, false // an escape with nothing after it would take what is written after the line
			}
			i++
			if line[i] == '\n' {
				continue // a line continuation is gone before the line is read: a word may start after it where one could before (a # there is still a comment's)
			}
		case '$':
			if i+1 < len(line) && line[i+1] == '(' {
				j := closingParen(line, i+1)
				if j < 0 {
					return line, false // a substitution left open
				}
				i = j // past its ): what it holds ends no command of this line
			}
		case '`':
			j := strings.IndexByte(line[i+1:], '`')
			if j < 0 {
				return line, false // a substitution left open
			}
			i += j + 1 // past the closing `
		}
		start = false
	}
	return line, true
}

// powerShellFirstCommand is the words of line's first simple command as PowerShell reads it: line
// up to the first of these outside quotes: ; | & a newline, a group's ( ) { }, a redirection's <
// or >, or a comment's # at a word's start. The & that begins the command is the call operator,
// and part of it.
func powerShellFirstCommand(line string) (first string, whole bool) {
	if psAmbiguous(line) {
		return line, false // a blank, a dash or a quote of PowerShell's that this does not follow
	}
	start, begun := true, false // at a word's start; past the command's first character
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case ' ', '\t':
			start = true
			continue
		case '\n', '\r', ';', '|', '(', ')', '{', '}', '<', '>': // a carriage return is a new line to PowerShell, alone too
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
			if i >= len(line) {
				return line, false // left open: what is written after the line would be inside it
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
			if i >= len(line) {
				return line, false // left open
			}
		case '`':
			if i+1 >= len(line) {
				return line, false // an escape with nothing after it would take what is written after the line
			}
			if n := continuation(line, i); n > 0 {
				i += n
				continue // a line continuation is gone before the line is read: a # after it is still a comment's
			}
			i++
		}
		start, begun = false, true
	}
	return line, true
}

// continuation is how many bytes after the ` at line[i] make a PowerShell line continuation with
// it: the newline (1), or a carriage return and the newline (2); 0 when it is no continuation.
func continuation(line string, i int) int {
	switch {
	case i+1 < len(line) && line[i+1] == '\n':
		return 1
	case i+2 < len(line) && line[i+1] == '\r' && line[i+2] == '\n':
		return 2
	}
	return 0
}

// psEscapes is whether c, after PowerShell's escape character, makes another character than
// itself: a null, a bell, a backspace, an escape, a form feed, a newline, a carriage return, a
// tab, a character by its number, a vertical tab. The word is then not the one read here.
func psEscapes(c byte) bool { return strings.IndexByte("0abefnrtuv", c) >= 0 }

// psChar is r as PowerShell's reader takes it. Its typographic quotes are ' or ", and its other
// dashes are -. Every other character past ASCII that is no letter, mark or digit is read as a
// blank: PowerShell ends a word at any separator (a no-break space, the Unicode spaces, the line
// and the paragraph separator) and at a next-line, and a blank is the careful reading of whatever
// else is no part of a name. A vertical tab and a form feed are its blanks too. Every other
// character is itself.
func psChar(r rune) rune {
	switch {
	case r == '\v', r == '\f':
		return ' '
	case r < 0x80:
		return r
	case r == 0x2018, r == 0x2019, r == 0x201a, r == 0x201b:
		return '\''
	case r == 0x201c, r == 0x201d, r == 0x201e:
		return '"'
	case unicode.Is(unicode.Pd, r):
		return '-'
	case unicode.IsLetter(r), unicode.IsMark(r), unicode.IsDigit(r):
		return r
	}
	return ' ' // a separator of any kind, a next-line, or any other sign past ASCII
}

// psAmbiguous is whether line holds a character PowerShell reads, or may read, as a blank, a dash
// or a quote that is not the plain one (psChar): any character past ASCII that is no letter, mark
// or digit. Such a line is read here for what it names and no further: where its words and its
// quotes end is PowerShell's to say.
func psAmbiguous(line string) bool {
	return strings.ContainsFunc(line, func(r rune) bool { return psChar(r) != r })
}

// psStopParsing is PowerShell's stop-parsing token. After it the rest of a command is the
// program's as written. PowerShell knows it by a word's value, however the word is quoted.
const psStopParsing = "--%"

// Simple is line's first simple command's words, and whether line is that command and its words
// reach its program as written, as the shell this OS runs command lines in reads it: line is
// those words and nothing more (FirstCommand), and none of them after the shell's own leading
// NAME=value words is one the shell changes (Word.Expands). Text written after such a line is one
// more argument of its program. PowerShell's call operator before the program is left out of the
// words.
//
// A PowerShell line is plain only when it is also written in the few characters whose reading is
// known all the way to a program (psPlain): the rules above say what this reader follows of
// PowerShell, and a line is not told on the strength of a reader that may have missed a rule.
func Simple(line string) (words []Word, plain bool) { return commandSimple(line) }

// Simple is line's words and whether they reach its program as written, as s reads it (Simple).
func (s Shell) Simple(line string) (words []Word, plain bool) {
	if s.kind == powershell || s.kind == winps {
		return powerShellSimple(line)
	}
	return simple(line, POSIXFirstCommand, POSIXWords)
}

// powerShellSimple is Simple for either PowerShell: the words this reader finds, plain only when
// the reader finds nothing against it and the line is written in psPlain's characters.
func powerShellSimple(line string) (words []Word, plain bool) {
	w, whole := simple(line, powerShellFirstCommand, powerShellWords)
	return w, whole && psPlain(line)
}

// psPlain is whether a PowerShell line is written in the few characters whose reading does not
// change on the way to a program, whatever stands between: PowerShell's own reading of a line, its
// way of handing a program its arguments (Windows PowerShell 5.1's or pwsh's), a batch file (an
// agent CLI's .cmd shim, whose arguments cmd.exe reads again), a script of PowerShell's own (its
// .ps1 shim), and a program that reads its command line in the system's code page. A list of what
// PowerShell does to a line can miss a rule, and three reviews each found one more; a list of what
// is let through cannot.
//
// The characters are ASCII letters and digits and _ - . / \ : = + ~, with spaces or tabs between
// words; and inside '…' or "…" a space, a comma, parentheses and the other kind of quote's
// apostrophe as well (” in '…' is one apostrophe). The call operator, & and a blank, may come
// first. A line with anything else is not plain: a backtick (an escape, or a continuation that a
// comment may follow), a $ or an @, a #, a comma outside quotes (see Word), a % or a ^ (cmd.exe's
// in a batch file), another operator, a control character, and every character past ASCII (a
// blank, a dash or a quote to PowerShell, or a letter the system's code page turns into a quote
// for a program that reads its command line so).
//
// And of a line in those characters, these are not plain either:
//   - a quote that does not close its word ('a'b, "a""b"): what PowerShell joins there is its own
//     to say;
//   - an empty quoted part: Windows PowerShell 5.1 hands a program no word for an empty one, so
//     the word before it takes the next (`--model ”` and a flag after it);
//   - a word with a space that ends in a backslash: 5.1 writes it between double quotes with the
//     backslash as it is, and a program reads that closing quote as an escaped one, taking the
//     words after it into this one;
//   - a word that begins with one dash and holds a . or a : or a quote: such a word is a parameter
//     to PowerShell, whose name ends at a . (-a.b is -a and .b) and which takes the word after a
//     last : for its value;
//   - a ~ that begins a word outside quotes, where pwsh may put the home folder.
func psPlain(line string) bool {
	i := 0
	blanks := func() {
		for i < len(line) && psBlank(line[i]) {
			i++
		}
	}
	blanks()
	if i < len(line) && line[i] == '&' { // the call operator, a word of its own before the program
		if i++; i >= len(line) || !psBlank(line[i]) {
			return false
		}
		blanks()
	}
	words := 0
	for i < len(line) {
		n, ok := psPlainWord(line[i:])
		if !ok {
			return false
		}
		i += n
		words++
		blanks()
	}
	return words > 0
}

// psPlainWord is how many bytes of rest, which begins at a word, make that word, and whether the
// word is one psPlain lets through.
func psPlainWord(rest string) (n int, ok bool) {
	// one dash and more: a parameter to PowerShell
	param := len(rest) > 1 && rest[0] == '-' && rest[1] != '-' && !psBlank(rest[1])
	if rest[0] == '~' {
		return 0, false
	}
	spaced, last := false, byte(0)
	i := 0
	for i < len(rest) && !psBlank(rest[i]) {
		c := rest[i]
		switch {
		case c == '\'' || c == '"':
			if param {
				return 0, false
			}
			empty := true
			for i++; ; i++ {
				if i >= len(rest) {
					return 0, false // left open
				}
				d := rest[i]
				if d == c {
					if c == '\'' && i+1 < len(rest) && rest[i+1] == '\'' { // '' in '…' is one apostrophe
						i++
						empty, last = false, '\''
						continue
					}
					break
				}
				if !psBare(d) && strings.IndexByte(" ,()", d) < 0 && !(d == '\'' && c == '"') {
					return 0, false
				}
				if d == ' ' {
					spaced = true
				}
				empty, last = false, d
			}
			if empty {
				return 0, false
			}
			if i++; i < len(rest) && !psBlank(rest[i]) {
				return 0, false // a quote closes its word
			}
		case psBare(c):
			if param && (c == '.' || c == ':') {
				return 0, false
			}
			last = c
			i++
		default:
			return 0, false
		}
	}
	if spaced && last == '\\' {
		return 0, false
	}
	return i, true
}

// psBlank is whether c is a blank between the words of a plain PowerShell line.
func psBlank(c byte) bool { return c == ' ' || c == '\t' }

// psBare is whether c is a character psPlain lets through outside quotes.
func psBare(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(`_-./\:=+~`, c) >= 0
}

func simple(line string, first func(string) (string, bool), split func(string) []Word) ([]Word, bool) {
	f, whole := first(line)
	w := split(f)
	if len(w) > 1 && w[0].Text == "&" && w[0].Bare == 1 { // PowerShell's call operator, before a quoted path
		w = w[1:]
	}
	// The shell's own variables come first, and what it expands in their values changes no word
	// of the program's. In any later word an expansion can take the word away or make several of
	// it (`--model $MODEL`, unset, leaves --model to take the next word for its value).
	own := 0
	for own < len(w) && w[own].Assignment() {
		own++
	}
	if slices.ContainsFunc(w[own:], func(x Word) bool { return x.Expands }) {
		whole = false
	}
	return w, whole
}

// closingParen is the index of the ) that closes the ( at line[i], a command substitution's:
// parentheses inside it are counted, and what is quoted or escaped there is passed over. -1 when
// it is left open.
func closingParen(line string, i int) int {
	depth := 0
	for ; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++ // the escaped byte is no parenthesis
		case '\'':
			k := strings.IndexByte(line[i+1:], '\'')
			if k < 0 {
				return -1
			}
			i += k + 1 // a ) in '…' closes nothing
		case '"':
			for i++; i < len(line) && line[i] != '"'; i++ {
				if line[i] == '\\' {
					i++
				}
			}
		case '(':
			depth++ // one inside another
		case ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// endsAt is line's first simple command when something at i ends it: line before i, less the
// blanks at its end, and never the whole line.
func endsAt(line string, i int) (string, bool) {
	return strings.TrimRight(line[:i], " \t\r"), false
}
