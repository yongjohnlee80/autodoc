package usershell

import (
	"slices"
	"strings"
	"testing"
)

func texts(ws []Word) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Text
	}
	return out
}

// A POSIX shell's words: a backslash escapes, '…' is literal, "…" keeps \ before anything it
// doesn't escape; an assignment is its NAME= unquoted.
func TestPOSIXWordsAreReadAsShDoes(t *testing.T) {
	for line, want := range map[string][]string{
		`/opt/a\ b/claude --model "haiku 4"`: {"/opt/a b/claude", "--model", "haiku 4"},
		`'it''s' "a\"b" "c\d"`:               {"its", `a"b`, `c\d`},
		`FOO=bar  claude`:                    {"FOO=bar", "claude"},
	} {
		if got := texts(POSIXWords(line)); !slices.Equal(got, want) {
			t.Errorf("POSIXWords(%q) = %q, want %q", line, got, want)
		}
	}
	if w := POSIXWords(`FOO=bar 'BAR'=x`); !w[0].Assignment() || w[1].Assignment() {
		t.Errorf("assignments: %+v, want the first alone", w)
	}
}

// PowerShell's words: a backslash is a character (a Windows path's separator); '…' with ” a quote;
// "…" and outside quotes, ` escapes; an operator (& ; | && ||) is a word of its own.
func TestPowerShellWordsKeepABackslash(t *testing.T) {
	ps := Shell{kind: powershell}
	for line, want := range map[string][]string{
		`& 'C:\Program Files\x\claude.cmd' --model "haiku 4"`: {"&", `C:\Program Files\x\claude.cmd`, "--model", "haiku 4"},
		`C:\tools\claude.exe --x`:                             {`C:\tools\claude.exe`, "--x"},
		`'it''s' "a""b" "c` + "`" + `"d" e` + "`" + ` f`:      {"it's", `a"b`, `c"d`, "e f"},
		// an operator is a word with blanks around it or none
		`&claude --model haiku`:                     {"&", "claude", "--model", "haiku"},
		`&"C:\Program Files\x\claude.cmd" --resume`: {"&", `C:\Program Files\x\claude.cmd`, "--resume"},
		`claude;codex|more&&a||b`:                   {"claude", ";", "codex", "|", "more", "&&", "a", "||", "b"},
		`'a;b' "c|d&e"`:                             {"a;b", "c|d&e"},
		// a ` ending a line joins it to the next; inside quotes the newline is the string's
		"claude `\n--resume \"a`\nb\"": {"claude", "--resume", "a\nb"},
	} {
		if got := texts(ps.Words(line)); !slices.Equal(got, want) {
			t.Errorf("PowerShell's Words(%q) = %q, want %q", line, got, want)
		}
		if got := texts((Shell{kind: winps}).Words(line)); !slices.Equal(got, want) {
			t.Errorf("Windows PowerShell's Words(%q) = %q, want %q", line, got, want)
		}
	}
	if got := texts((Shell{kind: posix}).Words(`a\ b`)); !slices.Equal(got, []string{"a b"}) {
		t.Errorf("/bin/sh's Words: %q, want POSIX's", got)
	}
}

// The words of a line's first simple command, as a POSIX shell reads it: what stands outside quotes
// and ends a command, begins another or redirects ends them; what is quoted or escaped does not.
func TestAPOSIXLinesFirstCommandEndsAtWhatEndsACommand(t *testing.T) {
	type first struct {
		command string
		whole   bool
	}
	for line, want := range map[string]first{
		`opencode --model x`:                           {`opencode --model x`, true},
		`opencode --prompt 'a && b; c | d' "e & f"`:    {`opencode --prompt 'a && b; c | d' "e & f"`, true},
		`opencode "a \" ; b"`:                          {`opencode "a \" ; b"`, true},
		`opencode \; x`:                                {`opencode \; x`, true},
		`opencode 2>&1`:                                {`opencode 2`, false},
		`opencode >log <&3`:                            {`opencode`, false},
		`opencode > --standalone`:                      {`opencode`, false},
		`opencode>log`:                                 {`opencode`, false},
		`opencode --model x < in`:                      {`opencode --model x`, false},
		`opencode --prompt 'a > b' "c < d"`:            {`opencode --prompt 'a > b' "c < d"`, true},
		`opencode a#b`:                                 {`opencode a#b`, true},
		`opencode 'left open && x`:                     {`opencode 'left open && x`, false},
		`opencode "left open; x`:                       {`opencode "left open; x`, false},
		`opencode --model x \`:                         {`opencode --model x \`, false},
		`opencode a\ b 'c' "d"`:                        {`opencode a\ b 'c' "d"`, true},
		"opencode \\\n--model x":                       {"opencode \\\n--model x", true},
		"open\\\ncode --model x":                       {"open\\\ncode --model x", true},
		"opencode --model x \\\n":                      {"opencode --model x \\\n", true},
		"opencode --model x \\\n# no flag here":        {"opencode --model x \\\n", false},
		"opencode --model x\\\n# one word, no comment": {"opencode --model x\\\n# one word, no comment", true},
		"opencode \\\n\\\n # two continuations":        {"opencode \\\n\\\n", false},
		``:                                             {``, true},
		`opencode && echo done`:                        {`opencode`, false},
		`opencode||read`:                               {`opencode`, false},
		`opencode; echo done`:                          {`opencode`, false},
		`opencode --model x ;`:                         {`opencode --model x`, false},
		`opencode | tee log`:                           {`opencode`, false},
		`opencode &`:                                   {`opencode`, false},
		`opencode &>log`:                               {`opencode`, false},
		"opencode\necho done":                          {`opencode`, false},
		"opencode\n":                                   {`opencode`, false},
		`opencode # note`:                              {`opencode`, false},
		`(opencode)`:                                   {``, false},
		`opencode $(cat flags)`:                        {`opencode $(cat flags)`, true},
		`KEY=$(pass show key) claude --resume`:         {`KEY=$(pass show key) claude --resume`, true},
		`opencode $(a (b; c) "d)" 'e)' \) | f) x`:      {`opencode $(a (b; c) "d)" 'e)' \) | f) x`, true},
		`opencode $(a; b) ; echo done`:                 {`opencode $(a; b)`, false},
		`opencode $(left open; x`:                      {`opencode $(left open; x`, false},
		"opencode `date; echo x` y":                    {"opencode `date; echo x` y", true},
		"opencode `left open; x":                       {"opencode `left open; x", false},
	} {
		if got, whole := POSIXFirstCommand(line); got != want.command || whole != want.whole {
			t.Errorf("POSIXFirstCommand(%q) = %q, %v; want %q, %v", line, got, whole, want.command, want.whole)
		}
	}
}

// PowerShell's: the & that begins a command is its call operator, and any other & ends it; ` is
// its escape; a group's braces end a command too.
func TestAPowerShellLinesFirstCommandEndsAtWhatEndsACommand(t *testing.T) {
	type first struct {
		command string
		whole   bool
	}
	for line, want := range map[string]first{
		`opencode --model x`:                             {`opencode --model x`, true},
		`& 'C:\Program Files\oc\opencode.exe' --model x`: {`& 'C:\Program Files\oc\opencode.exe' --model x`, true},
		`opencode "a; b" 'c | d' 'it''s & more'`:         {`opencode "a; b" 'c | d' 'it''s & more'`, true},
		"opencode `; x":                                  {"opencode `; x", true},
		`opencode; echo done`:                            {`opencode`, false},
		`opencode && echo done`:                          {`opencode`, false},
		`opencode | tee log`:                             {`opencode`, false},
		`opencode & echo done`:                           {`opencode`, false},
		`& opencode & echo done`:                         {`& opencode`, false},
		"opencode\r\necho done":                          {`opencode`, false},
		"opencode x\rSecond-Command":                     {`opencode x`, false}, // a carriage return alone is a new line
		`opencode # note`:                                {`opencode`, false},
		`opencode { x }`:                                 {`opencode`, false},
		`opencode > log`:                                 {`opencode`, false},
		`opencode 2>&1`:                                  {`opencode 2`, false},
		`opencode 'a > b'`:                               {`opencode 'a > b'`, true},
		`opencode 'left open; x`:                         {`opencode 'left open; x`, false},
		`opencode "left open | x`:                        {`opencode "left open | x`, false},
		"opencode --model x `":                           {"opencode --model x `", false},
		"opencode a` b 'c' \"d\"":                        {"opencode a` b 'c' \"d\"", true},
		"opencode `\n--model x":                          {"opencode `\n--model x", true},
		"opencode\u00a0--model x":                        {"opencode\u00a0--model x", false},
		"opencode \u2018a b\u2019":                       {"opencode \u2018a b\u2019", false},
		"opencode \u201ca; b\u201d":                      {"opencode \u201ca; b\u201d", false},
		"opencode \u2013model x":                         {"opencode \u2013model x", false},
		"opencode --model x `\n# no flag here":           {"opencode --model x `\n", false},
		"opencode --model x `\r\n# nor here":             {"opencode --model x `\r\n", false},
		`opencode $(x)`:                                  {`opencode $`, false},
	} {
		if got, whole := powerShellFirstCommand(line); got != want.command || whole != want.whole {
			t.Errorf("powerShellFirstCommand(%q) = %q, %v; want %q, %v", line, got, whole, want.command, want.whole)
		}
	}
}

// A word says whether its shell would change it before a program gets it. A POSIX shell expands a
// $ or a ` outside single quotes and unescaped, and a pattern or a brace outside quotes; what is
// single-quoted or escaped is as written, and so is a ~ (one word still).
func TestAPOSIXWordSaysWhetherItsShellExpandsIt(t *testing.T) {
	for line, want := range map[string]bool{
		`$MODEL`:        true,
		`a${MODEL}b`:    true,
		`"$MODEL"`:      true,
		`"a $MODEL b"`:  true,
		"`date`":        true,
		"\"`date`\"":    true,
		`*.go`:          true,
		`file?`:         true,
		`[ab]c`:         true,
		`{a,b}`:         true,
		`'$MODEL'`:      false,
		`\$MODEL`:       false,
		`"\$MODEL"`:     false,
		"'`date`'":      false,
		`"*.go"`:        false,
		`'[ab]?{c}'`:    false,
		`a\*`:           false,
		`~/work`:        false,
		`--model=a/b-1`: false,
		`NAME=value`:    false,
	} {
		w := POSIXWords(line)
		if len(w) != 1 || w[0].Expands != want {
			t.Errorf("POSIXWords(%q) = %+v, want one word, Expands %v", line, w, want)
		}
	}
	// a line continuation is gone before the words are split: it begins no word and ends none
	for line, want := range map[string][]string{
		"opencode \\\n --model x":  {"opencode", "--model", "x"},
		"opencode \\\n--model x":   {"opencode", "--model", "x"},
		"open\\\ncode --mo\\\ndel": {"opencode", "--model"},
		"opencode x \\\n":          {"opencode", "x"},
	} {
		if got := texts(POSIXWords(line)); !slices.Equal(got, want) {
			t.Errorf("POSIXWords(%q) = %q, want %q", line, got, want)
		}
	}
	for line, want := range map[string][]string{
		"opencode `\n --model x": {"opencode", "--model", "x"},
		"open`\ncode x `\r\n":    {"opencode", "x"},
	} {
		if got := texts(powerShellWords(line)); !slices.Equal(got, want) {
			t.Errorf("powerShellWords(%q) = %q, want %q", line, got, want)
		}
	}
	// a command substitution is one piece of its word, blanks and all
	for line, want := range map[string][]string{
		`KEY=$(pass show key) claude --resume`: {`KEY=$(pass show key)`, `claude`, `--resume`},
		`a$(b (c d) "e)" 'f)' g)h i`:           {`a$(b (c d) "e)" 'f)' g)h`, `i`},
		"x=`a b`y z":                           {"x=`a b`y", "z"},
		`$(left open`:                          {`$(left open`},
		"`left open":                           {"`left open"},
	} {
		w := POSIXWords(line)
		got := make([]string, len(w))
		for i := range w {
			got[i] = w[i].Text
		}
		if !slices.Equal(got, want) || !w[0].Expands {
			t.Errorf("POSIXWords(%q) = %q (the first expands: %v), want %q, the first expanding", line, got, len(w) > 0 && w[0].Expands, want)
		}
	}
	if w := POSIXWords(`opencode --model $MODEL 'a $b' --port 0`); len(w) != 6 || !w[2].Expands || w[0].Expands || w[1].Expands || w[3].Expands || w[4].Expands || w[5].Expands {
		t.Errorf("a line's words: %+v, want the third alone to expand", w)
	}
}

// PowerShell expands a $ outside single quotes and unescaped, and an @ that begins a word (a
// splat). It passes a native command's patterns on as written.
func TestAPowerShellWordSaysWhetherItsShellExpandsIt(t *testing.T) {
	for line, want := range map[string]bool{
		`$model`:       true,
		`a$model`:      true,
		`"$model"`:     true,
		`"a $model b"`: true,
		`@args`:        true,
		`'$model'`:     false,
		"`$model":      false,
		"\"`$model\"":  false,
		`user@host`:    false,
		`'@args'`:      false,
		`*.go`:         false,
		`C:\oc\x.exe`:  false,
	} {
		w := powerShellWords(line)
		if len(w) != 1 || w[0].Expands != want {
			t.Errorf("powerShellWords(%q) = %+v, want one word, Expands %v", line, w, want)
		}
	}
}

// PowerShell reads more characters than the plain ones as a blank, a dash or a quote, and knows its
// stop-parsing token by a word's value, however the word is quoted. Its words are split as it
// splits them, and the token is a word it takes for itself.
func TestPowerShellsOtherBlanksDashesAndQuotesAreReadAsItReadsThem(t *testing.T) {
	for line, want := range map[string][]string{
		"opencode\u00a0--model\u2003x\u0085y":       {"opencode", "--model", "x", "y"},
		"\u2018a b\u2019 \u201cc d\u201e e":         {"a b", "c d", "e"},
		"\u2013x \u2014y \u2015z":                   {"-x", "-y", "-z"},
		"a\vb\fc":                                   {"a", "b", "c"},
		"a\u2028b\u2029c":                           {"a", "b", "c"},                                        // the line and the paragraph separator
		"a\u200bb\ufeffc\u00b7d":                    {"a", "b", "c", "d"},                                   // whatever else past ASCII is no letter: read as a blank
		"\u2010x \u2212y":                           {"-x", "y"},                                            // a hyphen is a dash; a minus sign is no dash, and so a blank
		"Jos\u00e9 \u6a21\u578b cafe\u0301 x\u0663": {"Jos\u00e9", "\u6a21\u578b", "cafe\u0301", "x\u0663"}, // letters, marks and digits are themselves
	} {
		if got := texts(powerShellWords(line)); !slices.Equal(got, want) {
			t.Errorf("powerShellWords(%q) = %q, want %q", line, got, want)
		}
	}
	for line, want := range map[string]bool{
		`--%`:          true,
		`'--%'`:        true,
		`"--%"`:        true,
		`--'%'`:        true, // its value is what counts
		"`--%":         true,
		"\u2013-%":     true, // an en dash is a dash
		`a--%`:         false,
		`--%b`:         false,
		`'--% '`:       false,
		`a,b`:          true, // a list: a program is given it as several words
		`'a,b'`:        false,
		`"a,b"`:        false,
		"a`nb":         true, // an escape that makes another character
		"\"a`tb\"":     true,
		"\"`u{2d}-%\"": true,
		"a``b":         false, // an escaped ` is itself
		"a` b":         false,
		`--model=--%`:  false,
	} {
		w := powerShellWords(line)
		if len(w) != 1 || w[0].Expands != want {
			t.Errorf("powerShellWords(%q) = %+v, want one word, Expands %v (the stop-parsing token by its value)", line, w, want)
		}
	}
	// to a POSIX shell it is a word like any other
	if w := POSIXWords(`opencode --% '--%'`); len(w) != 3 || w[1].Expands || w[2].Expands {
		t.Errorf("POSIXWords: %+v, want no word of it expanding", w)
	}
}

// A PowerShell line is plain only in the characters psPlain names, each of them tried here outside
// quotes, in single quotes and in double quotes: a list of what is let through, so a character
// nobody thought of is not.
func TestAPowerShellLineIsPlainOnlyInItsFewCharacters(t *testing.T) {
	alnum := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' }
	for c := range byte(0x80) { // every ASCII character
		s := string(rune(c))
		bare := alnum(c) || strings.Contains(`_-./\:=+~`, s)
		for line, want := range map[string]bool{
			"opencode a" + s + "b":     bare || c == ' ' || c == '\t', // a blank: two words
			"opencode 'a" + s + "b'":   bare || strings.Contains(" ,()", s),
			"opencode \"a" + s + "b\"": bare || strings.Contains(" ,()'", s),
		} {
			if got := psPlain(line); got != want {
				t.Errorf("psPlain(%q) = %v, want %v", line, got, want)
			}
		}
	}
	for line, want := range map[string]bool{
		"":                       false,
		"   ":                    false,
		"&":                      false,
		"& ":                     false,
		"& opencode":             true,
		"&\topencode":            true,
		"&opencode":              false,
		"opencode & x":           false, // the call operator comes first or not at all
		"opencode 'o''brien'":    true,  // two apostrophes in single quotes are one
		"opencode ''''":          true,  // an apostrophe alone
		"opencode ''":            false,
		`opencode ""`:            false,
		"opencode x=''":          false,
		"opencode 'left open":    false,
		`opencode "left open`:    false,
		"opencode 'a''":          false, // left open after the apostrophe
		"opencode 'a b'":         true,
		`opencode 'a b\'`:        false, // a space, and a last backslash
		`opencode 'ab\'`:         true,  // no space: no quote is written around it
		`opencode 'a b\c'`:       true,
		`opencode x='a b\'`:      false,
		`opencode 'a b'\`:        false, // a quote closes its word
		"opencode 'a'b":          false,
		"opencode 'a''b'":        true,
		`opencode "a""b"`:        false,
		"opencode x='a' y":       true,
		"opencode -a":            true,
		"opencode -a=b/c":        true,
		"opencode -a.b":          false,
		"opencode -a:":           false,
		"opencode -a:b":          false,
		"opencode -'a'":          false,
		`opencode -"a"`:          false,
		"opencode --a.b:c":       true, // two dashes: no parameter of PowerShell's
		"opencode --'a.b'":       true,
		"opencode -":             true,
		"opencode - .":           true,
		"opencode '-a.b'":        true, // quoted from its start: a word like any other
		"opencode a-b.c:d":       true,
		"opencode ~":             false,
		"opencode ~/x":           false,
		"opencode x~1":           true,
		"opencode '~/x'":         true,
		"~/bin/opencode":         false,
		"opencode\rx":            false,
		"opencode\nx":            false,
		"opencode x\u00a0":       false,
		"opencode \u00e9":        false,
		"opencode '\u2019'":      false,
		"opencode \u2018a\u2019": false,
	} {
		if got := psPlain(line); got != want {
			t.Errorf("psPlain(%q) = %v, want %v", line, got, want)
		}
	}
	// what is plain is a line this reader reads whole, with no word of it one the shell changes
	for _, line := range []string{"opencode --model x", `& 'C:\a b\x.exe' 'o''brien' "it's (x)" --a='b,c' -d=e x~1`} {
		if !psPlain(line) {
			t.Errorf("psPlain(%q) = false, want true", line)
		}
		if _, whole := simple(line, powerShellFirstCommand, powerShellWords); !whole {
			t.Errorf("the reader does not read the plain line %q as its words and nothing more", line)
		}
	}
}

// A line is its words as written when it is one simple command of words alone and none of them,
// after the shell's own leading variables, is one the shell changes: text written after such a
// line is one more argument of its program. For PowerShell it must also be written in the few
// characters whose reading is known all the way to a program (psPlain), which leaves out every
// line the reviews found one at a time: the stop-parsing token in any spelling, a blank, a dash or
// a quote of PowerShell's that is not the plain one, an escape (a continuation, and one at a
// word's start, which PowerShell passes over so that a # after it begins a comment), a comma
// outside quotes, an empty quoted word. Either way the first word read is still the program, so a
// line that is refused is refused as its own kind's.
func TestALineIsItsWordsAsWritten(t *testing.T) {
	for _, sh := range []Shell{{Program: "pwsh", kind: powershell}, {Program: "powershell", kind: winps}} {
		for line, want := range map[string][]string{
			`opencode`:                 {"opencode"},
			`opencode --model x`:       {"opencode", "--model", "x"},
			"  opencode\t--model  x  ": {"opencode", "--model", "x"},
			`& 'C:\Program Files\oc\opencode.exe' --model x`:           {`C:\Program Files\oc\opencode.exe`, "--model", "x"},
			`& "C:\Program Files (x86)\oc\opencode.exe" -c`:            {`C:\Program Files (x86)\oc\opencode.exe`, "-c"},
			`opencode --model anthropic/claude-sonnet-4.5 --port 4096`: {"opencode", "--model", "anthropic/claude-sonnet-4.5", "--port", "4096"},
			`opencode --dir='C:\my dir' -s ses_1`:                      {"opencode", `--dir=C:\my dir`, "-s", "ses_1"},
			`opencode 'a,b' "c,d" 'o''brien' "it's"`:                   {"opencode", "a,b", "c,d", "o'brien", "it's"},
			`opencode C:\x\ 'C:\x\' --log-level=DEBUG`:                 {"opencode", `C:\x\`, `C:\x\`, "--log-level=DEBUG"},
			`opencode '~/notes' --x=~/y -`:                             {"opencode", "~/notes", "--x=~/y", "-"},
			`opencode '-a.b' "-x:" --a.b --x:y`:                        {"opencode", "-a.b", "-x:", "--a.b", "--x:y"},
		} {
			w, plain := sh.Simple(line)
			if !plain || !slices.Equal(texts(w), want) {
				t.Errorf("%s: Simple(%q) = %q, %v; want %q, as written", sh.Program, line, texts(w), plain, want)
			}
		}
		for _, line := range []string{
			`opencode --% --model x`,
			`opencode --model x --%`,
			`opencode '--%' x`,
			`opencode "--%" x`,
			`opencode --'%' x`,
			"opencode `--% x",
			"opencode\u00a0--% x",
			"opencode\u00a0--model x",
			"opencode \u2018--%\u2019 x",
			"opencode \u201ca b\u201d",
			"opencode \u2013model x",
			"opencode\u2028--model x",     // a line separator: a blank to PowerShell
			"opencode\u2029--% x",         // a paragraph separator
			"opencode --%\u2028--model x", // the token, ended by a line separator
			"opencode --%\u2029--model x", // and by a paragraph separator
			"opencode\u200b--model x",     // and any other sign past ASCII is read as one
			"opencode a,b",
			"opencode --tools a, b",
			"opencode a`nb",
			"opencode \"a`tb\"",
			"opencode \"`u{2d}-%\"",
			"opencode x\rSecond-Command", // a carriage return alone is a new line
			"opencode x\r\nSecond-Command",
			`opencode $model`,
			`opencode "$model"`,
			`opencode @args`,
			`opencode 'left open`,
			"opencode x `",
			"opencode x `\n# a comment after a continuation",
			`opencode x # a comment`,
			`opencode; x`,
			`opencode | x`,
			`opencode > out`,
			`opencode {x}`,
			`opencode (x)`,
			// an escape at a word's start is passed over by PowerShell, whatever blank follows it, and
			// a # after it begins a comment: the flag written after the line would be inside it
			"opencode `\r# note",
			"opencode ` # note",
			"opencode `\t# note",
			"opencode `\n# note",
			"opencode `\r\n# note",
			// and no escape is followed any more, inside a word or as a continuation
			"opencode a` b",
			"opencode a``b",
			"opencode `\n--model x",
			// an empty word: Windows PowerShell 5.1 hands a program none
			`opencode --model ''`,
			`opencode --model ""`,
			`opencode --model=''`,
			// a word with a space that ends in a backslash
			`opencode 'a b\'`,
			`opencode --dir="C:\my dir\"`,
			// a parameter to PowerShell, whose name ends at a . and which takes the word after a :
			`opencode -a.b`,
			`opencode -x:`,
			`opencode -x:y`,
			`opencode -'x'`,
			// a quote that does not close its word
			`opencode 'a'b`,
			`opencode "a""b"`,
			`opencode 'a'"b"`,
			// what a batch file's cmd.exe, or PowerShell itself, may read as more than a character
			`opencode a--% --%b '--% '`,
			`opencode 'a $b'`,
			`opencode "c; d"`,
			`opencode 'a%b'`,
			`opencode a^b`,
			`opencode a#b`,
			`opencode user@host`,
			`opencode *.go`,
			`opencode ~/x`,
			"opencode 'a\tb'",
			"opencode a\vb",
			`&opencode x`,
			// and every character past ASCII, a letter too
			"opencode Jos\u00e9",
			"opencode '\u6a21\u578b'",
			"opencode x\u02ba", // a modifier letter that a code page's best fit turns into a double quote
		} {
			w, plain := sh.Simple(line)
			if plain {
				t.Errorf("%s: Simple(%q) is its words as written (%q); want it not", sh.Program, line, texts(w))
			}
			if len(w) == 0 || w[0].Text != "opencode" {
				t.Errorf("%s: Simple(%q): its words %q; want the program read first all the same", sh.Program, line, texts(w))
			}
		}
	}
	sh := Shell{Program: "/bin/sh", kind: posix}
	for line, want := range map[string][]string{
		`opencode --model x`:                       {"opencode", "--model", "x"},
		`FOO=$BAR KEY=$(pass show key) opencode x`: {"FOO=$BAR", "KEY=$(pass show key)", "opencode", "x"},
		`opencode --% '--%'`:                       {"opencode", "--%", "--%"},
		"opencode \\\n--model x":                   {"opencode", "--model", "x"},
	} {
		w, plain := sh.Simple(line)
		if !plain || !slices.Equal(texts(w), want) {
			t.Errorf("sh: Simple(%q) = %q, %v; want %q, as written", line, texts(w), plain, want)
		}
	}
	for _, line := range []string{
		`opencode $MODEL`, `FOO=1 opencode $MODEL`, `opencode x \`, "opencode \\\n# a comment", `opencode > out`, `opencode 'left open`,
		`opencode *`, `opencode; x`,
	} {
		if w, plain := sh.Simple(line); plain {
			t.Errorf("sh: Simple(%q) is its words as written (%q); want it not", line, texts(w))
		}
	}
}
