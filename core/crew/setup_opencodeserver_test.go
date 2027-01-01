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

// TestSetupForOpenCodeGivesItNoTabs: OpenCode 2 keeps its tabs by folder, so two agents in one would
// share them. The tabs are off for the agent's start, whatever a value already set says of them, and
// the rest of that value stays; one that can't be read refuses the start and is not shown.
func TestSetupForOpenCodeGivesItNoTabs(t *testing.T) {
	dir := opencodeOnPath(t, opencodeNewerHelp)
	set := func(v string) (crew.Setup, error) {
		in := opencodeToldItsCommand(t, dir, "opencode")
		if v != "" {
			in.Env["OPENCODE_CLI_CONFIG_CONTENT"] = v
		}
		return crew.SetupFor(in, "")
	}
	for v, want := range map[string]string{
		"": `{"tabs":{"mode":"off"}}`,
		`{"theme":{"name":"a<b"},"n":9007199254740993}`: `{"n":9007199254740993,"tabs":{"mode":"off"},"theme":{"name":"a<b"}}`,
		`{"tabs":{"mode":"on","layout":"vertical"}}`:    `{"tabs":{"layout":"vertical","mode":"off"}}`,
	} {
		if s, err := set(v); err != nil || s.Env["OPENCODE_CLI_CONFIG_CONTENT"] != want {
			t.Errorf("%s: %s, %v; want %s", v, s.Env["OPENCODE_CLI_CONFIG_CONTENT"], err, want)
		}
	}
	for _, v := range []string{"private", `["private"]`, "null", `{"tabs":"private"}`, `{} "private"`, `{}}`} {
		if _, err := set(v); err == nil || !strings.Contains(err.Error(), "OPENCODE_CLI_CONFIG_CONTENT") || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: %v; want a refusal that names the variable and not its value", v, err)
		}
	}
}

// TestSetupForOpenCodeAsksTheProgramItsCommandNamesByPath: a command that names its program by a
// path is asked at that path, whatever else of the name stands on the agent's PATH. A host that
// starts the command through a shell which finds a bare name another way than the OS does (the
// window, under PowerShell) tells the setup the path of the file it starts, and what is asked is
// then what is started: an OpenCode that takes --standalone is given it though an older one
// stands first on PATH, and an older one is given none though a newer one stands there.
func TestSetupForOpenCodeAsksTheProgramItsCommandNamesByPath(t *testing.T) {
	newer, older := opencodeOnPath(t, opencodeNewerHelp), opencodeOnPath(t, opencodeOlderHelp)
	at := func(dir string) string { return filepath.Join(dir, "opencode"+exeSuffix) }
	for name, c := range map[string]struct {
		path, program string
		want          []string
	}{
		"the newer by its path, the older on PATH": {older, at(newer), []string{crew.OpenCodeStandalone}},
		"the older by its path, the newer on PATH": {newer, at(older), nil},
	} {
		s, err := crew.SetupFor(opencodeToldItsCommand(t, c.path, c.program, "--model", "x"), "")
		if err != nil || !slices.Equal(s.Argv, c.want) {
			t.Errorf("%s: argv %q, %v; want %q: the program asked is the one its command names", name, s.Argv, err, c.want)
		}
	}
	// the control: the same two, the command naming none of them by a path, follow PATH
	for name, c := range map[string]struct {
		path string
		want []string
	}{
		"the older on PATH": {older, nil},
		"the newer on PATH": {newer, []string{crew.OpenCodeStandalone}},
	} {
		s, err := crew.SetupFor(opencodeToldItsCommand(t, c.path, "opencode", "--model", "x"), "")
		if err != nil || !slices.Equal(s.Argv, c.want) {
			t.Errorf("%s, the command a bare name: argv %q, %v; want %q", name, s.Argv, err, c.want)
		}
	}
}

// TestSetupForOpenCodeLeavesACommandThatChoseItsServer: OpenCode refuses --standalone given twice,
// and together with --server, so a command that names either is left as it is and its OpenCode is
// never run to be read (the PATH here holds none: a read would refuse the start). One naming
// --server is the user's choice of a server, and the setup says once what that means. A --standalone
// before a -- is the command's own.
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
		if says := strings.Contains(err.Error(), "--help gave no answer within 300ms"); says != (name == "help hangs") {
			t.Errorf("%s: %v; want the one that hung, and it alone, said to have given no answer in time", name, err)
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

// TestSetupForOpenCodeRefusesACommandThatEndsItsOptions: a command that ends its options (--) has
// no place left for a flag. With an OpenCode that takes --standalone the start is refused, saying
// where to put it, and nothing is written: it would otherwise run on the shared server. A
// --standalone after the -- is no option. An OpenCode before the flag starts as it is.
func TestSetupForOpenCodeRefusesACommandThatEndsItsOptions(t *testing.T) {
	newer, older := opencodeOnPath(t, opencodeNewerHelp), opencodeOnPath(t, opencodeOlderHelp)
	for name, command := range map[string][]string{
		"a -- and a project":          {"opencode", "--model", "x", "--", "project"},
		"a --standalone after the --": {"opencode", "--", "--standalone"},
		"a --server after the --":     {"opencode", "--", "--server", "http://127.0.0.1:4096"},
	} {
		in := opencodeToldItsCommand(t, newer, command...)
		s, err := crew.SetupFor(in, "")
		if err == nil || !strings.Contains(err.Error(), "put --standalone before the --") || !strings.Contains(err.Error(), "as another agent") {
			t.Errorf("%s, with an OpenCode that takes the flag: %+v %v; want the start refused, saying where to put it", name, s, err)
		}
		if entries, _ := os.ReadDir(in.DataDir); len(entries) != 0 {
			t.Errorf("%s: the data folder holds %d entries after a refused start, want nothing written", name, len(entries))
		}
		s, err = crew.SetupFor(opencodeToldItsCommand(t, older, command...), "")
		if err != nil || len(s.Argv) != 0 || len(s.Notices) != 0 {
			t.Errorf("%s, with an OpenCode before the flag: argv %q, notices %q, %v; want it started as it is", name, s.Argv, s.Notices, err)
		}
	}
}

// TestEverySetupReadsItsCLIsHelpAnew: no answer of a CLI's help is kept from one setup to the next.
// A wrapper that picks its CLI by the agent's folder or environment can print one --version line
// for both, so nothing but the help of this start says which one it runs: an older OpenCode's
// help, kept from one folder, would start a newer OpenCode in another with no --standalone. The
// stand-in plays one version and two helps, the newer where its folder holds .codex-newer or
// CODEX_PICK is newer. Each setup reads its own, in either order, and so does a Codex's. One
// binary asked as a Codex and then as an OpenCode is read for each.
func TestEverySetupReadsItsCLIsHelpAnew(t *testing.T) {
	picked := func(t *testing.T) string { // a folder whose marker picks the newer CLI
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".codex-newer"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	for _, first := range []string{"older", "newer"} {
		order := []string{"older", "newer"}
		if first == "newer" {
			slices.Reverse(order)
		}
		// by the folder
		bin := newCLI(t, "opencode", codexPlays{"version", "1.0.0", "help", opencodeOlderHelp, "newer/version", "1.0.0", "newer/help", opencodeNewerHelp})
		for _, which := range order {
			in := opencodeToldItsCommand(t, bin, "opencode")
			want := []string(nil)
			if which == "newer" {
				in.Dir, want = picked(t), []string{crew.OpenCodeStandalone}
			}
			if s, err := crew.SetupFor(in, ""); err != nil || !slices.Equal(s.Argv, want) {
				t.Errorf("by the folder, %s first, the %s folder: argv %q, %v; want %q, read from this start's own help", first, which, s.Argv, err, want)
			}
		}
		// by the environment, in one folder
		bin = newCLI(t, "opencode", codexPlays{"version", "1.0.0", "help", opencodeOlderHelp, "newer/version", "1.0.0", "newer/help", opencodeNewerHelp})
		dir := t.TempDir()
		for _, which := range order {
			in := opencodeToldItsCommand(t, bin, "opencode")
			in.Dir = dir
			want := []string(nil)
			if which == "newer" {
				in.Env["CODEX_PICK"], want = "newer", []string{crew.OpenCodeStandalone}
			}
			if s, err := crew.SetupFor(in, ""); err != nil || !slices.Equal(s.Argv, want) {
				t.Errorf("by the environment, %s first, picking the %s: argv %q, %v; want %q, read from this start's own help", first, which, s.Argv, err, want)
			}
		}
		// a Codex's the same way
		cbin := newCodex(t, codexPlays{"version", "1.0.0", "help", "usage: codex", "newer/version", "1.0.0", "newer/help", codexNewerHelp})
		for _, which := range order {
			in := crew.SetupInput{Kind: crew.KindCodex, Host: crew.HostNvim, Env: map[string]string{"PATH": cbin}, Dir: t.TempDir()}
			want := []string(nil)
			if which == "newer" {
				in.Dir, want = picked(t), []string{"--no-daemon"}
			}
			if s, err := crew.SetupFor(in, ""); err != nil || !slices.Equal(s.Argv, want) {
				t.Errorf("a Codex by the folder, %s first, the %s folder: argv %q, %v; want %q", first, which, s.Argv, err, want)
			}
		}
	}
	// one binary whose help answers both questions, each its own way
	bin := codexOnPath(t, codexNewerHelp+"\n"+opencodeNewerHelp)
	s, err := crew.SetupFor(crew.SetupInput{Kind: crew.KindCodex, Host: crew.HostNvim, Env: map[string]string{"PATH": bin}, Dir: t.TempDir()}, "")
	if err != nil || !slices.Equal(s.Argv, []string{"--no-daemon"}) {
		t.Fatalf("the Codex read: %+v %v; want --no-daemon", s, err)
	}
	s, err = crew.SetupFor(opencodeToldItsCommand(t, t.TempDir(), filepath.Join(bin, "codex"+exeSuffix)), "")
	if err != nil || !slices.Equal(s.Argv, []string{crew.OpenCodeStandalone}) {
		t.Fatalf("the same binary read as an OpenCode: argv %q, %v; want --standalone, read from its help and not from Codex's answer", s.Argv, err)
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
// as its kind's own CLI and its options tells a setup no word of it. For an OpenCode such a command
// starts only when it says itself how it is kept off the shared server, where the word is known to
// reach OpenCode: --standalone or --server after the word named opencode and before a bare --,
// with nothing before that word but NAME=value words, env and NAME=value words, or mise exec, its
// tools and --. Any other is refused whatever it says (a shell, another launcher, a launcher's own
// option, a wrapper of another name), saying what to do and never repeating a word of the command
// (a variable's value among them). One let start by --server is said to the user, as a command
// told to the setup is. Every other kind reads no word of its command, and is never refused here.
func TestACommandAHostCouldNotReadIsRefusedForOpenCodeAlone(t *testing.T) {
	for _, kind := range []string{crew.KindClaude, crew.KindCodex, crew.KindAgy, "agent", ""} {
		if notices, err := crew.UnreadCommand(kind, []string{"env", "FOO=1", "wrapped", "--server", "x"}); err != nil || len(notices) != 0 {
			t.Errorf("kind %q: notices %q, %v; want no refusal and nothing said: it reads no word of its command", kind, notices, err)
		}
	}
	its := map[string]bool{"opencode": true, "--standalone": true, "--server": true, "mise": true, "exec": true} // the refusal's own words
	for name, words := range map[string][]string{
		"no word at all":                              nil,
		"a variable, and no flag":                     {"API_TOKEN=s3cr3t-value", "opencode", "--model", "x"},
		"longer words":                                {"FOO=1", "opencode", "--standalone-ish", "--servers", "x"},
		"the flags as values":                         {"FOO=1", "opencode", "--note=--standalone", "x--server"},
		"the flag after OpenCode's own --":            {"env", "opencode", "--", "--standalone"},
		"the flag before the word named opencode":     {"env", "--standalone", "opencode", "--model", "x"},
		"env with an option of its own":               {"env", "-i", "API_TOKEN=s3cr3t-value", "opencode", "--standalone"},
		"env with an option that takes a word":        {"env", "-u", "EDITOR", "opencode", "--standalone"},
		"env splitting a string":                      {"env", "-S", "bash -c", "opencode", "--standalone"},
		"a variable, then env":                        {"FOO=1", "env", "opencode", "--standalone"},
		"a word that is no NAME=value":                {"a/b=c", "opencode", "--standalone"},
		"a name that begins with a digit":             {"1A=b", "opencode", "--standalone"},
		"a word that begins with =":                   {"=x", "opencode", "--standalone"},
		"mise exec with an option in place of its --": {"mise", "exec", "node@22", "-x", "opencode", "--standalone"},
		"a wrapper":                                   {"wrapped", "--model", "x"},
		"a wrapper that says the flag":                {"wrapped", "--standalone=true"},
		"a wrapper with a -- of its own":              {"wrapped", "--", "--standalone"},
		"a wrapper before opencode":                   {"wrapped", "opencode", "--standalone"},
		"another launcher":                            {"nice", "opencode", "--standalone"},
		"a shell given the flag after its line":       {"bash", "-c", "opencode", "--standalone"},
		"a shell whose line says the flag":            {"bash", "-lc", "opencode --standalone"},
		"a shell under another name":                  {"mysh", "-c", "opencode", "--standalone"},
		"a shell behind env":                          {"env", "FOO=1", "bash", "-c", "opencode", "--standalone"},
		"mise exec with no --":                        {"mise", "exec", "opencode", "--standalone"},
		"mise exec with an option of its own":         {"mise", "exec", "-c", "true", "--", "opencode", "--standalone"},
		"mise exec with nothing after its --":         {"mise", "exec", "--"},
		"mise exec before another program":            {"mise", "exec", "--", "wrapped", "opencode", "--standalone"},
		"another command of mise's":                   {"mise", "run", "task", "--", "opencode", "--standalone"},
		"the flag before a Windows OpenCode":          {"runner", "--standalone", `C:\oc\OpenCode.exe`},
	} {
		notices, err := crew.UnreadCommand(crew.KindOpenCode, words)
		if len(notices) != 0 {
			t.Errorf("%s: a refused command's notices %q, want none", name, notices)
		}
		if err == nil || !strings.Contains(err.Error(), "put --standalone after opencode") || !strings.Contains(err.Error(), "as another agent") {
			t.Errorf("%s: %v; want a refusal that names --standalone and what is at stake", name, err)
			continue
		}
		for _, w := range words {
			if len(w) > 3 && !its[w] && strings.Contains(err.Error(), w) {
				t.Errorf("%s: the refusal repeats the command's word %q: %v", name, w, err)
			}
		}
		if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "API_TOKEN") {
			t.Errorf("%s: the refusal repeats a variable of the command: %v", name, err)
		}
	}
	for name, words := range map[string][]string{
		"--standalone after a variable":         {"OPENCODE_CONFIG=/x/config.json", "opencode", "--model", "x", "--standalone"},
		"--server and its value after two":      {"PATH=/x", "_B2=", "opencode", "--server", "http://127.0.0.1:4096"},
		"--server=value behind env":             {"env", "FOO=1", "BAR=2", "opencode", "--model", "x", "--server=http://127.0.0.1:4096"},
		"env at a path, with no variable":       {"/usr/bin/env", "opencode", "--standalone"},
		"--standalone behind mise exec":         {"mise", "exec", "opencode@2", "node@22", "--", "opencode", "--standalone"},
		"mise x with no tool, the flag's value": {"mise", "x", "--", "/opt/oc/opencode", "--standalone=true"},
		"the flag before OpenCode's own --":     {"FOO=1", "opencode", "--standalone", "--", "x"},
		"after a Windows OpenCode":              {`C:\oc\OpenCode.exe`, "--standalone"},
		"behind a Windows mise":                 {`C:\bin\Mise.EXE`, "x", "--", "opencode.exe", "--standalone"},
	} {
		notices, err := crew.UnreadCommand(crew.KindOpenCode, words)
		if err != nil {
			t.Errorf("%s: %v; want no refusal: the command says it itself, where OpenCode reads it", name, err)
		}
		// a server the command names is said to the user, as it is for a command told to the setup
		served := slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(w, "--server") })
		if served && (len(notices) != 1 || saidOf(notices, "the server its command names") != 1 || saidOf(notices, "as another agent") != 1) {
			t.Errorf("%s: notices %q; want one, saying the server its command names and that it may act as another agent", name, notices)
		}
		if !served && len(notices) != 0 {
			t.Errorf("%s: notices %q; want none for a server of its own", name, notices)
		}
	}
}
