package usershell

import (
	"slices"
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

// A line's first simple command, as a POSIX shell reads it: what stands outside quotes and ends a
// command, or begins another, ends it; a redirection's & and what is quoted or escaped do not.
func TestAPOSIXLinesFirstCommandEndsAtWhatEndsACommand(t *testing.T) {
	type first struct {
		command string
		whole   bool
	}
	for line, want := range map[string]first{
		`opencode --model x`:                        {`opencode --model x`, true},
		`opencode --prompt 'a && b; c | d' "e & f"`: {`opencode --prompt 'a && b; c | d' "e & f"`, true},
		`opencode "a \" ; b"`:                       {`opencode "a \" ; b"`, true},
		`opencode \; x`:                             {`opencode \; x`, true},
		`opencode 2>&1`:                             {`opencode 2>&1`, true},
		`opencode >log <&3`:                         {`opencode >log <&3`, true},
		`opencode a#b`:                              {`opencode a#b`, true},
		`opencode 'unterminated && x`:               {`opencode 'unterminated && x`, true},
		``:                                          {``, true},
		`opencode && echo done`:                     {`opencode`, false},
		`opencode||read`:                            {`opencode`, false},
		`opencode; echo done`:                       {`opencode`, false},
		`opencode --model x ;`:                      {`opencode --model x`, false},
		`opencode | tee log`:                        {`opencode`, false},
		`opencode &`:                                {`opencode`, false},
		`opencode &>log`:                            {`opencode`, false},
		"opencode\necho done":                       {`opencode`, false},
		"opencode\n":                                {`opencode`, false},
		`opencode # note`:                           {`opencode`, false},
		`(opencode)`:                                {``, false},
		`opencode $(cat flags)`:                     {`opencode $`, false},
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
		`opencode # note`:                                {`opencode`, false},
		`opencode { x }`:                                 {`opencode`, false},
		`opencode $(x)`:                                  {`opencode $`, false},
	} {
		if got, whole := powerShellFirstCommand(line); got != want.command || whole != want.whole {
			t.Errorf("powerShellFirstCommand(%q) = %q, %v; want %q, %v", line, got, whole, want.command, want.whole)
		}
	}
}
