package app

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
	"github.com/yongjohnlee80/autodoc/tui"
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

// TestWhichSessionAWindowOpens: --new is an id of its own each time, and the workspace stays the one
// asked for; --session and --new together are refused; neither is no session, with no daemon asked.
func TestWhichSessionAWindowOpens(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		id, ws, err := sessionFlags{fresh: true}.open(t.Context(), "", "notes")
		if err != nil || ws != "notes" || seen[id] || sessionhost.CheckID(id) != nil {
			t.Fatalf("--new: %q, %q, %v", id, ws, err)
		}
		seen[id] = true
	}
	if id, ws, err := (sessionFlags{}).open(t.Context(), "", "notes"); id != "" || ws != "notes" || err != nil {
		t.Errorf("neither: %q, %q, %v", id, ws, err)
	}
	if _, _, err := (sessionFlags{name: "x", fresh: true}).open(t.Context(), "", ""); err == nil || !strings.Contains(err.Error(), "one of them") {
		t.Errorf("both: %v", err)
	}
}

// TestARelaunchNamesItsSession: the program that takes this one's place is told the session, whatever
// its arguments say.
func TestARelaunchNamesItsSession(t *testing.T) {
	was := execProgram
	defer func() { execProgram = was }()
	var got []string
	execProgram = func(_ string, _, env []string) error { got = env; return errors.New("not replaced") }
	_ = afterRun(errors.Join(tui.RelaunchIn{Session: "abc"}, errors.New("another")))
	if !slices.Contains(got, tui.EnvSessionNext+"=abc") {
		t.Error("the session isn't named")
	}
	for _, in := range []tui.RelaunchIn{{Session: "abc"}, {From: "abc"}, {From: "abc", Agents: true}} {
		if back := tui.ReadNext(in.Next()); back != in {
			t.Errorf("%+v is read back as %+v", in, back)
		}
	}
	_ = afterRun(tui.ErrRelaunch)
	if slices.ContainsFunc(got, func(v string) bool { return strings.HasPrefix(v, tui.EnvSessionNext+"=") }) {
		t.Error("a session is named that nobody chose")
	}
}
