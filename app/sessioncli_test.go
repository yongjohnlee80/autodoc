package app

import (
	"bytes"
	"strings"
	"testing"
)

// TestTheSessionCommand: what it takes, and what it refuses before it asks any daemon.
func TestTheSessionCommand(t *testing.T) {
	for _, c := range []struct {
		args   []string
		rest   string
		config string
		ok     bool
	}{
		{[]string{"session", "list", "--all"}, "list --all", "", true},
		{[]string{"--config", "c.toml", "session", "end", "x"}, "end x", "c.toml", true},
		{[]string{"session"}, "", "", true},
		{[]string{"--session-host", "x"}, "", "", false},
		{[]string{"crew", "list"}, "", "", false},
		{nil, "", "", false},
	} {
		rest, config, ok := sessionCommandArgs(c.args)
		if strings.Join(rest, " ") != c.rest || config != c.config && c.ok || ok != c.ok {
			t.Errorf("%q: %q, %q, %v", c.args, rest, config, ok)
		}
	}
	var out, errOut bytes.Buffer
	if code := sessionMain(t.Context(), "", nil, &out, &errOut); code != 0 || !strings.Contains(out.String(), "autodoc session end <session>") {
		t.Errorf("with nothing asked: %d, %q", code, out.String())
	}
	for _, args := range [][]string{{"nonsense"}, {"end"}, {"rename", "x"}, {"list", "x"}, {"list", "--nonsense"}, {"history", "a", "b"}} {
		errOut.Reset()
		if code := sessionMain(t.Context(), "", args, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "usage: autodoc session") {
			t.Errorf("%q: %d, %q", args, code, errOut.String())
		}
	}
}
