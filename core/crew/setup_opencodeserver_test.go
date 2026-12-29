package crew_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// The --help of an OpenCode that takes --standalone (lines of 2.5.1's), and of one before it (lines
// of 1.19.6's; 0.15.31 and 1.0.0 print the same command's line, narrower).
const (
	opencodeNewerHelp = "USAGE\n  opencode <subcommand> [flags] [<directory>]\n\nFLAGS\n  --standalone            Run with a private server instead of the background service\n  --server string         Connect to a server URL instead of the background service"
	opencodeOlderHelp = "Commands:\n  opencode [project]           start opencode tui                                          [default]\n\nOptions:\n  -m, --model         model to use in the format of provider/model                          [string]\n      --port          port to listen on                                                     [number]"
)

// opencodeOnPath is a folder holding an opencode whose --help prints help and whose --version names
// a build, to stand as an agent's PATH.
func opencodeOnPath(t *testing.T, help string) string {
	t.Helper()
	return newCLI(t, "opencode", codexPlays{"version", "2.5.1", "help", help})
}

// opencodeToldItsCommand is a window's setup input for an OpenCode agent whose command's words are
// command, its PATH path.
func opencodeToldItsCommand(t *testing.T, path string, command ...string) crew.SetupInput {
	t.Helper()
	return crew.SetupInput{Kind: crew.KindOpenCode, Host: crew.HostWindow, Command: command,
		Env: map[string]string{"PATH": path}, DataDir: t.TempDir(), Dir: t.TempDir()}
}

// saidOf is how many of notices hold text.
func saidOf(notices []string, text string) int {
	return len(slices.DeleteFunc(slices.Clone(notices), func(n string) bool { return !strings.Contains(n, text) }))
}

// TestSetupForOpenCodeToldItsCommandGivesItAServerOfItsOwn: from OpenCode 2 a plain `opencode` is a
// client of one background server for the user, kept with the environment of whichever OpenCode
// started it, so a second agent would act as the first. A setup told the agent's command gives an
// OpenCode that takes --standalone (its --help says) that flag, once, whatever else the command
// carries: the program the command names is the one read, by its path too, never another on PATH.
// An OpenCode before the flag starts as before: it would refuse the flag, and has no shared server
// to keep off. Its plugin's config is the setup's either way.
func TestSetupForOpenCodeToldItsCommandGivesItAServerOfItsOwn(t *testing.T) {
	newer := opencodeOnPath(t, opencodeNewerHelp)
	for name, in := range map[string]crew.SetupInput{
		"the command alone":     opencodeToldItsCommand(t, newer, "opencode"),
		"with its own flags":    opencodeToldItsCommand(t, newer, "opencode", "--model", "a b", "--port", "0"),
		"the program by a path": opencodeToldItsCommand(t, t.TempDir(), filepath.Join(newer, "opencode"+exeSuffix), "--model", "x"),
	} {
		s, err := crew.SetupFor(in, "")
		if err != nil || !slices.Equal(s.Argv, []string{crew.OpenCodeStandalone}) || s.Env["OPENCODE_CONFIG_CONTENT"] == "" {
			t.Errorf("%s: argv %q, config %q, %v; want --standalone alone, and its plugin's config", name, s.Argv, s.Env["OPENCODE_CONFIG_CONTENT"], err)
		}
		if len(s.Notices) != 0 {
			t.Errorf("%s: notices %q; want none", name, s.Notices)
		}
	}
	older := opencodeOnPath(t, opencodeOlderHelp)
	s, err := crew.SetupFor(opencodeToldItsCommand(t, older, "opencode", "--model", "x"), "")
	if err != nil || len(s.Argv) != 0 || len(s.Notices) != 0 || s.Env["OPENCODE_CONFIG_CONTENT"] == "" {
		t.Errorf("an OpenCode before --standalone: %+v %v; want no flag, no notice, its plugin's config, as before", s, err)
	}
}

// TestSetupForOpenCodeLeavesACommandThatChoseItsServer: OpenCode refuses --standalone given twice,
// and together with --server, so a command that names either is left as it is and its OpenCode is
// never run to be read (the PATH here holds none: a read would refuse the start). One naming
// --server is the user's choice of a server, and the setup says once what that means; one that
// ends its options (--) has no place for a flag after it, and the setup says so. A --standalone
// before the -- is the command's own.
func TestSetupForOpenCodeLeavesACommandThatChoseItsServer(t *testing.T) {
	for _, c := range []struct {
		name    string
		command []string
		said    string // what its one notice holds; "" for none
	}{
		{"its own --standalone", []string{"opencode", "--model", "x", "--standalone"}, ""},
		{"--standalone with a value", []string{"opencode", "--standalone=true"}, ""},
		{"--standalone before a --", []string{"opencode", "--standalone", "--", "--server"}, ""},
		{"--server and its value", []string{"opencode", "--model", "x", "--server", "http://127.0.0.1:4096"}, "the server its command names"},
		{"--server=value", []string{"opencode", "--server=http://127.0.0.1:4096"}, "the server its command names"},
		{"a -- ending its options", []string{"opencode", "--model", "x", "--", "--standalone"}, "ends its options (--)"},
	} {
		s, err := crew.SetupFor(opencodeToldItsCommand(t, t.TempDir(), c.command...), "")
		if err != nil || len(s.Argv) != 0 || s.Env["OPENCODE_CONFIG_CONTENT"] == "" {
			t.Errorf("%s: argv %q, %v; want no flag added, no OpenCode read, its plugin's config", c.name, s.Argv, err)
			continue
		}
		if c.said == "" && len(s.Notices) != 0 {
			t.Errorf("%s: notices %q; want none", c.name, s.Notices)
		}
		if c.said != "" && (len(s.Notices) != 1 || saidOf(s.Notices, c.said) != 1 || saidOf(s.Notices, "as another agent") != 1) {
			t.Errorf("%s: notices %q; want one, saying %q and that it may act as another agent", c.name, s.Notices, c.said)
		}
	}
}

// TestSetupForOpenCodeNotToldItsCommandAddsNothing: a host that doesn't say the agent's command
// (Neovim's, which keeps its own agents off the shared server, or a window whose profile runs a
// wrapper of another name) is given no flag, since a second --standalone would stop the agent's
// start; and no OpenCode is run to be read, so one that isn't found refuses nothing.
func TestSetupForOpenCodeNotToldItsCommandAddsNothing(t *testing.T) {
	for name, path := range map[string]string{"an OpenCode that takes the flag": opencodeOnPath(t, opencodeNewerHelp), "no OpenCode on PATH": t.TempDir()} {
		for _, host := range []string{crew.HostNvim, crew.HostWindow} {
			in := opencodeToldItsCommand(t, path)
			in.Host, in.Program = host, "opencode"
			s, err := crew.SetupFor(in, "")
			if err != nil || len(s.Argv) != 0 || len(s.Notices) != 0 || s.Env["OPENCODE_CONFIG_CONTENT"] == "" {
				t.Errorf("%s, host %s, no command told: %+v %v; want no flag, no notice, its plugin's config", name, host, s, err)
			}
		}
	}
}

// TestSetupForOpenCodeRefusesAnOpenCodeItCantRead: told a command that names no server, the setup
// must know whether its OpenCode takes --standalone: a start without it could run in another
// agent's server, and one with it would fail on an OpenCode before the flag. An OpenCode that
// isn't found, whose --help fails, or that doesn't answer within the probe's time, is unknown: the
// start is refused, saying why and what to do, never taken as an OpenCode before the flag; and
// nothing is written for a start that is refused.
func TestSetupForOpenCodeRefusesAnOpenCodeItCantRead(t *testing.T) {
	crew.SetCLIProbeTimeout(t, 300*time.Millisecond)
	for name, path := range map[string]string{
		"not found":    t.TempDir(),
		"help fails":   newCLI(t, "opencode", codexPlays{"fail", ""}),
		"help hangs":   newCLI(t, "opencode", codexPlays{"version", "2.5.1", "helphang", ""}),
		"version only": newCLI(t, "opencode", codexPlays{"version", "2.5.1"}),
	} {
		in := opencodeToldItsCommand(t, path, "opencode", "--model", "x")
		start := time.Now()
		s, err := crew.SetupFor(in, "")
		if err == nil || !strings.Contains(err.Error(), "can't tell whether OpenCode takes --standalone") || !strings.Contains(err.Error(), "put --standalone in its command") {
			t.Errorf("%s: %+v %v; want the start refused, naming --standalone and the remedy", name, s, err)
		}
		took := time.Since(start)
		if took > 3*time.Second {
			t.Errorf("%s: the setup took %v, want it bounded by the probe's time", name, took)
		}
		if name == "help hangs" && took < 300*time.Millisecond {
			t.Errorf("%s: the setup took %v, under the probe's time: the stand-in failed, it didn't hang", name, took)
		}
		if entries, _ := os.ReadDir(in.DataDir); len(entries) != 0 {
			t.Errorf("%s: the data folder holds %d entries after a refused start, want nothing written", name, len(entries))
		}
	}
}

// TestSetupForOpenCodeNeverKeepsAFailedProbe: a probe that failed, or ran out of time, is not what
// that OpenCode is: once the same OpenCode answers, the next setup reads it and gives it
// --standalone.
func TestSetupForOpenCodeNeverKeepsAFailedProbe(t *testing.T) {
	// a time a test binary's start fits in (the stand-in is one), -race and Windows included; the
	// hanging --help sleeps 5 s, past it
	crew.SetCLIProbeTimeout(t, 3*time.Second)
	for name, failing := range map[string]string{"fails": "fail", "hangs": "hang"} {
		bin := newCLI(t, "opencode", codexPlays{"version", "2.5.1", "help", opencodeNewerHelp})
		broken := filepath.Join(bin, "broken")
		if err := os.WriteFile(broken, []byte(failing), 0o600); err != nil {
			t.Fatal(err)
		}
		in := opencodeToldItsCommand(t, bin, "opencode")
		if s, err := crew.SetupFor(in, ""); err == nil {
			t.Fatalf("%s: %+v; want the start refused while its OpenCode can't be read", name, s)
		}
		if err := os.Remove(broken); err != nil {
			t.Fatal(err)
		}
		s, err := crew.SetupFor(in, "")
		if err != nil || !slices.Equal(s.Argv, []string{crew.OpenCodeStandalone}) {
			t.Errorf("%s, then answering: %+v %v; want --standalone (the failure wasn't kept)", name, s, err)
		}
	}
}

// TestACLIsAnswerIsKeptByTheFlagAsked: what a CLI's help answers is kept by its binary, its time,
// its --version line and the question asked, so one binary read for Codex's --no-daemon is read
// again as an OpenCode, never answered from the first. The stand-in's help answers both, each its
// own way: a Codex's "yes" given to the OpenCode question would be no OpenCode's answer at all, and
// would refuse the start.
func TestACLIsAnswerIsKeptByTheFlagAsked(t *testing.T) {
	bin := codexOnPath(t, codexNewerHelp+"\n"+opencodeNewerHelp) // its --help names --no-daemon, and reads as an OpenCode that takes --standalone
	s, err := crew.SetupFor(crew.SetupInput{Kind: crew.KindCodex, Host: crew.HostNvim, Env: map[string]string{"PATH": bin}, Dir: t.TempDir()}, "")
	if err != nil || !slices.Equal(s.Argv, []string{"--no-daemon"}) {
		t.Fatalf("the Codex read: %+v %v; want --no-daemon", s, err)
	}
	s, err = crew.SetupFor(opencodeToldItsCommand(t, t.TempDir(), filepath.Join(bin, "codex"+exeSuffix)), "")
	if err != nil || !slices.Equal(s.Argv, []string{crew.OpenCodeStandalone}) {
		t.Fatalf("the same binary read as an OpenCode: argv %q, %v; want --standalone, read from its help and not from Codex's answer", s.Argv, err)
	}
	s, err = crew.SetupFor(crew.SetupInput{Kind: crew.KindCodex, Host: crew.HostNvim, Env: map[string]string{"PATH": bin}, Dir: t.TempDir()}, "")
	if err != nil || !slices.Equal(s.Argv, []string{"--no-daemon"}) {
		t.Fatalf("the Codex read again: %+v %v; want --no-daemon still", s, err)
	}
}

// TestSetupForOpenCodeRefusesAHelpThatIsNotOpenCodes: an OpenCode before --standalone starts
// without it, on what its --help says alone, so that answer is given only to an OpenCode's own
// help: one with a line that begins with its command and what it takes. A wrapper named opencode
// whose help only mentions OpenCode, or has a --standalone of its own, or holds the command in a
// sentence, is another program's: the start is refused, saying what to do, and nothing is written.
func TestSetupForOpenCodeRefusesAHelpThatIsNotOpenCodes(t *testing.T) {
	for name, help := range map[string]string{
		"a wrapper's help that mentions opencode":        "Usage: run-opencode [ARGS]...\nRuns opencode with our settings.",
		"a flag's line alone":                            "      --standalone   keep to itself",
		"a wrapper with a --standalone of its own":       "Usage: oc-wrap [OPTION]... (runs opencode)\n  --standalone   keep the wrapper to itself",
		"OpenCode's command in a sentence":               "this tool wraps opencode <subcommand> [flags]\n  --standalone   wrap alone",
		"a longer command's line":                        "Commands:\n  opencode-dev [project]       start opencode tui",
		"an OpenCode's line with neither flag nor older": "USAGE\n  opencode <command> [flags]\n  the older opencode [project] is gone",
		"a help that says nothing":                       "",
	} {
		in := opencodeToldItsCommand(t, opencodeOnPath(t, help), "opencode", "--model", "x")
		s, err := crew.SetupFor(in, "")
		if err == nil || !strings.Contains(err.Error(), "doesn't read as OpenCode's") || !strings.Contains(err.Error(), "put --standalone in its command") {
			t.Errorf("%s: %+v %v; want the start refused as no OpenCode's help, with the remedy", name, s, err)
		}
		if entries, _ := os.ReadDir(in.DataDir); len(entries) != 0 {
			t.Errorf("%s: the data folder holds %d entries after a refused start, want nothing written", name, len(entries))
		}
	}
	// the flag in a sentence is no line of its own: an OpenCode before it starts as it is
	older := opencodeOlderHelp + "\n      --print-logs    print logs to stderr (server logs need --standalone)"
	if s, err := crew.SetupFor(opencodeToldItsCommand(t, opencodeOnPath(t, older), "opencode"), ""); err != nil || len(s.Argv) != 0 {
		t.Errorf("an older OpenCode whose help mentions the flag in a sentence: argv %q, %v; want no flag", s.Argv, err)
	}
	// a short form beside the flag is still the flag's line
	newer := "USAGE\n  opencode <subcommand> [flags]\nFLAGS\n  --standalone, -S        Run with a private server"
	if s, err := crew.SetupFor(opencodeToldItsCommand(t, opencodeOnPath(t, newer), "opencode"), ""); err != nil || !slices.Equal(s.Argv, []string{crew.OpenCodeStandalone}) {
		t.Errorf("a flag's line with a short form beside it: argv %q, %v; want --standalone", s.Argv, err)
	}
}

// TestACommandAHostCouldNotReadIsRefusedForOpenCodeAlone: a host that can't read an agent's command
// as its kind's own CLI and its options (a variable or a launcher first, a wrapper, more than one
// command) tells a setup no word of it. For an OpenCode such a command must say itself how it is
// kept off the shared server, with --standalone or --server among its first command's words, or
// the host refuses it, saying what to do and never repeating a word of the command (a variable's
// value among them). Every other kind reads no word of its command, and is never refused here.
func TestACommandAHostCouldNotReadIsRefusedForOpenCodeAlone(t *testing.T) {
	for _, kind := range []string{crew.KindClaude, crew.KindCodex, crew.KindAgy, "agent", ""} {
		if err := crew.UnreadCommand(kind, []string{"env", "FOO=1", "wrapped"}); err != nil {
			t.Errorf("kind %q: %v; want no refusal: it reads no word of its command", kind, err)
		}
	}
	for name, words := range map[string][]string{
		"a launcher first":    {"env", "-i", "API_TOKEN=s3cr3t-value", "opencode", "--model", "x"},
		"a wrapper":           {"wrapped", "--model", "x"},
		"no word at all":      nil,
		"longer words":        {"wrapped", "--standalone-ish", "--servers", "x"},
		"the flags as values": {"wrapped", "--note=--standalone", "x--server"},
	} {
		err := crew.UnreadCommand(crew.KindOpenCode, words)
		if err == nil || !strings.Contains(err.Error(), "put --standalone in the command") || !strings.Contains(err.Error(), "as another agent") {
			t.Errorf("%s: %v; want a refusal that names --standalone and what is at stake", name, err)
			continue
		}
		for _, w := range words {
			if len(w) > 3 && w != "opencode" && strings.Contains(err.Error(), w) {
				t.Errorf("%s: the refusal repeats the command's word %q: %v", name, w, err)
			}
		}
	}
	for name, words := range map[string][]string{
		"--standalone behind a launcher": {"mise", "exec", "opencode@2", "--", "opencode", "--standalone"},
		"--standalone with a value":      {"wrapped", "--standalone=true"},
		"--server and its value":         {"PATH=/x", "opencode", "--server", "http://127.0.0.1:4096"},
		"--server=value":                 {"wrapped", "--server=http://127.0.0.1:4096"},
	} {
		if err := crew.UnreadCommand(crew.KindOpenCode, words); err != nil {
			t.Errorf("%s: %v; want no refusal: the command says it itself", name, err)
		}
	}
}
