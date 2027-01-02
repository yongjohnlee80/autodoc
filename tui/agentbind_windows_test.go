//go:build windows

package tui

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	corecrew "github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/internal/usershell"
)

// TestAnAgentStartsTheFileItsSetupIsTold: an OpenCode agent's setup asks the program whether it
// takes --standalone, and a Codex agent's whether it takes --no-daemon, and the flag is then written
// after the agent's command. The file
// asked and the file started must be one. PowerShell, left to itself, takes a script of its own
// (opencode.ps1) before any program PATHEXT names, in each folder of PATH in turn, while a program
// is asked as the OS finds one: npm installs an agent CLI as both, side by side.
//
// So the window binds the command (agents' boundCommand, usershell's Bind). Here a crew start runs
// whole, in Windows PowerShell 5.1 and in pwsh where the runner has it: the setup's seam records
// what it is told, the command the tab would start is run for real, and each stand-in says which
// file it is (a mark as its first argument; the .exe prints its arguments alone). The line as
// written is run beside it, to show what PowerShell itself would have started.
//
//   - A script and a program side by side: the program is told and started, where PowerShell alone
//     starts the script.
//   - A folder with the script alone, before one with a program: the start is refused, the setup
//     is asked nothing and nothing is spawned. PowerShell alone starts that script.
//   - No script: the file PATHEXT's order gives, which is PowerShell's own choice too.
//   - A path with no extension is found the same way in its own folder; a path that names its
//     file is told and started as written.
//   - A folder whose name has a space and an apostrophe (a user's own folder, where npm installs)
//     and a word with a space: the path the line is bound to is quoted, the program is started
//     and each word reaches it whole.
func TestAnAgentStartsTheFileItsSetupIsTold(t *testing.T) {
	for cli, flag := range map[string]string{"opencode": "--standalone", "codex": "--no-daemon"} {
		t.Run(cli, func(t *testing.T) { startsTheFileItsSetupIsTold(t, cli, flag) })
	}
}

func startsTheFileItsSetupIsTold(t *testing.T, cli, flag string) {
	exe := printingCLI(t, "o'brien dir", "agent.exe")
	root := t.TempDir()
	sys32 := filepath.Join(os.Getenv("SystemRoot"), "System32")
	quote := usershell.Commands(procenv.Env(nil)).Quote
	// a stand-in for a file of an installation: a batch file or a script that hands the printing
	// CLI its mark and then its own arguments, or the printing CLI itself (an .exe)
	put := func(folder, name, mark string) string {
		t.Helper()
		dir := filepath.Join(root, folder)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		var text []byte
		switch strings.ToLower(filepath.Ext(name)) {
		case ".cmd", ".bat":
			text = []byte("@\"" + exe + "\" " + mark + " %*\r\n")
		case ".ps1":
			text = []byte("& " + quote(exe) + " " + mark + " @args\r\n")
		case ".exe":
			var err error
			if text, err = os.ReadFile(exe); err != nil {
				t.Fatal(err)
			}
		default:
			text = []byte("#!/bin/sh\nexit 1\n") // npm's script for /bin/sh: no program to Windows
		}
		if err := os.WriteFile(path, text, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	put("npm", cli, "")
	npmCmd := put("npm", cli+".cmd", "CMD-npm")
	put("npm", cli+".ps1", "PS1-npm")
	put("script", cli+".ps1", "PS1-script")
	nativeExe := put("native", cli+".exe", "")
	put("native", cli+".cmd", "CMD-native")
	batBat := put("bat", cli+".bat", "BAT-bat")
	put("bat", cli+".cmd", "CMD-bat")
	// the two of them with no file of the bare name beside them: PowerShell takes a file a rooted
	// path names exactly before it looks for one with an extension, and such a file is no program
	pairCmd := put("pair", cli+".cmd", "CMD-pair")
	put("pair", cli+".ps1", "PS1-pair")
	userCmd := put("o'brien smith", cli+".cmd", "CMD-user")
	put("o'brien smith", cli+".ps1", "PS1-user")
	at := func(folder string) string { return filepath.Join(root, folder) }

	type row struct {
		name    string
		path    []string // the folders of PATH, before the shell's own
		command string
		told    string   // the program its setup is told, "" when the start is refused
		ran     []string // what the started file prints: its mark, if it has one, then its arguments
		alone   []string // what the line as written prints, run by the same PowerShell
		words   []string // the command's words after its program, as its setup is told them: --model x when nil
	}
	rest := []string{"--model", "x", flag}
	marked := func(mark string) []string { return append([]string{mark}, rest...) }
	spaced := []string{"--dir", "a b", "--note=c d"}
	rows := []row{
		{name: "a script and a program side by side", path: []string{at("npm")}, command: cli + " --model x",
			told: npmCmd, ran: marked("CMD-npm"), alone: marked("PS1-npm")},
		{name: "a script alone before a program", path: []string{at("script"), at("npm")}, command: cli + " --model x",
			alone: marked("PS1-script")},
		{name: "no script: PATHEXT's order, an .exe first", path: []string{at("native"), at("npm")}, command: cli + " --model x",
			told: nativeExe, ran: rest, alone: rest},
		{name: "no script: PATHEXT's order, a .bat before a .cmd", path: []string{at("bat")}, command: cli + " --model x",
			told: batBat, ran: marked("BAT-bat"), alone: marked("BAT-bat")},
		{name: "a path with no extension", path: []string{at("native")}, command: "& " + quote(filepath.Join(at("pair"), cli)) + " --model x",
			told: pairCmd, ran: marked("CMD-pair"), alone: marked("PS1-pair")},
		{name: "a path that names its file", path: []string{at("native")}, command: "& " + quote(npmCmd) + " --model x",
			told: npmCmd, ran: marked("CMD-npm"), alone: marked("CMD-npm")},
		{name: "the name with its extension", path: []string{at("script"), at("npm")}, command: cli + ".cmd --model x",
			told: npmCmd, ran: marked("CMD-npm"), alone: marked("CMD-npm")},
		{name: "a folder with a space and an apostrophe, and words with a space", path: []string{at("o'brien smith")},
			command: cli + " --dir 'a b' --note='c d'", words: spaced,
			told: userCmd, ran: slices.Concat([]string{"CMD-user"}, spaced, []string{flag}), alone: slices.Concat([]string{"PS1-user"}, spaced, []string{flag})},
	}

	shells := map[string]string{"winps": filepath.Join(sys32, "WindowsPowerShell", "v1.0")}
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		shells["pwsh"] = filepath.Dir(pwsh)
	}
	// run is what the printing CLI is given when prog runs args in env
	run := func(prog string, args, env []string, dir string) ([]string, error) {
		cmd := exec.Command(prog, args...)
		cmd.Env, cmd.Dir = append(slices.Clone(env), argvPrinterEnv+"=1"), dir
		out, err := cmd.Output()
		if err != nil {
			return nil, err
		}
		var got []string
		if err := json.Unmarshal(out, &got); err != nil {
			return nil, errors.New(err.Error() + ": " + string(out))
		}
		return got, nil
	}
	for label, shellDir := range shells {
		for _, r := range rows {
			t.Run(label+"/"+r.name, func(t *testing.T) {
				profile, err := json.Marshal([]map[string]string{{"name": cli, "command": r.command, "codename": cli + "-one"}})
				if err != nil {
					t.Fatal(err)
				}
				a, c, _ := crewAgents(t, string(profile))
				// scripts may run: what PowerShell alone would start is then seen, whatever the runner's policy
				seamsOf(a).env = seamsOf(a).env.With("PATH="+strings.Join(append(slices.Clone(r.path), shellDir, sys32), ";"),
					"PATHEXT=.COM;.EXE;.BAT;.CMD", "PSExecutionPolicyPreference=Bypass")
				setup := seamsOf(a).agentSetupRun
				var told []string
				asked := 0
				seamsOf(a).agentSetupRun = func(kind, dir, workspace string, command, environ []string) (corecrew.Setup, error) {
					asked++
					told = slices.Clone(command)
					s, err := setup(kind, dir, workspace, command, environ)
					if s.Env == nil {
						s.Env = map[string]string{}
					}
					if cli == "opencode" && s.Env["OPENCODE_CONFIG_CONTENT"] == "" {
						s.Env["OPENCODE_CONFIG_CONTENT"] = "{}"
					}
					if !slices.Contains(s.Argv, flag) {
						s.Argv = append(s.Argv, flag) // as for one that takes it
					}
					return s, err
				}
				p, _ := a.Profile(cli + "-one")
				instance, err := a.StartInstance(p)
				if err != nil {
					t.Fatal(err)
				}
				awaitStart(t, c, instance)
				started, spawned, startErr := startedCmd(a, c, instance)

				// what PowerShell itself starts for the line as written, the flag after it
				prog, args := usershell.Commands(seamsOf(a).Env()).Run(r.command + " " + flag)
				env := started.Env
				if !spawned {
					env = seamsOf(a).Env().Environ()
				}
				alone, err := run(prog, args, env, c.ws.root)
				if err != nil || !slices.Equal(alone, r.alone) {
					t.Errorf("the line as written gives the CLI %q (%v), want %q: what PowerShell itself starts", alone, err, r.alone)
				}

				if r.told == "" {
					if refusal := instance.State().Refusal; !errors.Is(refusal, usershell.ErrScript) || asked != 0 || spawned || startErr == nil {
						t.Fatalf("refusal %v, setup asked %d times, spawned %v (%v); want the start refused for the script, nothing asked and nothing spawned",
							refusal, asked, spawned, startErr)
					}
					if msg := instance.State().Refusal.Error(); !strings.Contains(msg, filepath.Join(r.path[0], cli+".ps1")) {
						t.Errorf("the refusal %q does not name the script", msg)
					}
					return
				}
				if startErr != nil || !spawned || instance.State().Refusal != nil {
					t.Fatalf("its start: spawned %v, %v, refusal %v; want it started (the window's notices: %q)",
						spawned, startErr, instance.State().Refusal, c.notes)
				}
				words := r.words
				if words == nil {
					words = []string{"--model", "x"}
				}
				if want := append([]string{r.told}, words...); asked != 1 || !slices.EqualFunc(told, want, strings.EqualFold) {
					t.Errorf("its setup was asked %d times and told %q, want once, %q: the file that is started", asked, told, want)
				}
				got, err := run(started.Path, started.Args, started.Env, started.Dir)
				if err != nil || !slices.Equal(got, r.ran) {
					t.Errorf("the command the tab starts gives the CLI %q (%v), want %q: the file its setup was told", got, err, r.ran)
				}
			})
		}
	}
}
