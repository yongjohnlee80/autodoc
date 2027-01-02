package agents

// AN AGENT'S CREW SETUP: what an agent of a window holding a crew scope is started with, the agents'
// own: its session, its folder's names, and the setup the agent's autodoc gives (crew setup) with
// the files it writes into the agent's folder. The crew host (crewhost.go) registers the session and
// publishes its context.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
	corepaths "github.com/yongjohnlee80/autodoc/core/paths"
	"github.com/yongjohnlee80/autodoc/internal/proctree"
)

// crewSetupOf is the setup of a crew agent of kind whose folder is dir, as the agent's own autodoc
// (bin, on config) answers it: `autodoc crew setup --kind K --host window --autodoc <bin>
// --agent-dir <dir>` (docs/decisions/crew.md: every host asks, none builds), told the folder of the
// workspace the agent may write in (workspace, "" for none: AgentProfile.writesIn), and the words of the
// agent's command (command, AgentProfile.setupCommand) when the window can say them. Its mail
// mode, argv, env, allowance, folder files and after-steps are that build's. The profile's
// environment (environ) is the process's own, never on its command line, which any user can read.
func CrewSetupOf(bin, config, kind, dir, workspace string, command, environ []string) (crew.Setup, error) {
	ctx, cancel := context.WithTimeout(context.Background(), crewSetupTimeout)
	defer cancel()
	args, err := CrewSetupArgs(config, kind, dir, workspace, bin, command)
	if err != nil {
		return crew.Setup{}, fmt.Errorf("crew setup: %w", err)
	}
	cmd := proctree.NoWindow(exec.CommandContext(ctx, bin, args...))
	cmd.Dir = dir
	cmd.Env = environ
	out, err := cmd.Output()
	if ctx.Err() != nil { // killed: how it ended says nothing of it
		return crew.Setup{}, fmt.Errorf("crew setup gave no answer within %v", crewSetupTimeout)
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return crew.Setup{}, fmt.Errorf("crew setup: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return crew.Setup{}, fmt.Errorf("crew setup: %w", err)
	}
	var s crew.Setup
	if err := json.Unmarshal(out, &s); err != nil {
		return crew.Setup{}, fmt.Errorf("unexpected output from crew setup: %q", strings.TrimSpace(string(out)))
	}
	return s, nil
}

// writeFolderFiles writes a setup's folder files into the agent's folder dir, each private to this
// user (writePrivate: an MCP config names the build and the session's server), an earlier one
// replaced: each path stays inside it (filepath.IsLocal), as SetupFor holds.
func writeFolderFiles(dir string, files []crew.FolderFile) error {
	for _, f := range files {
		if !filepath.IsLocal(f.Path) {
			return fmt.Errorf("%w: %q", crew.ErrFolderFile, f.Path)
		}
		p := filepath.Join(dir, f.Path)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := WritePrivate(p, []byte(f.Content)); err != nil {
			return err
		}
	}
	return nil
}

// crewSession is one agent's session, as registered under the window's scope.
type CrewSession struct {
	ID, Profile, Scope string
	Epoch              int64
	Dir                string // the folder whose context file names it
}

// CrewFileName is identity as one path element: core/paths.Name's, so a separator or a name Windows
// reserves is escaped, a scope's ':' is kept where the OS can hold one (escaped on Windows), no
// element holds a '%' a program could percent-decode, and two identities never share a name.
func CrewFileName(identity string) string { return corepaths.Name(identity) }

// ParseCrewFileName reverses CrewFileName: an error for an element it does not write on this OS.
func ParseCrewFileName(element string) (string, error) { return corepaths.ParseName(element) }

// crewSetupTimeout bounds a crew start's setup: one run of the agent's own autodoc, which may write
// a file of AutoDoc's own (OpenCode's plugin), run the agent's CLI once to read its --help, and prints
// its answer.
const crewSetupTimeout = crew.CLIProbeMost + 10*time.Second

// crewSetupArgs is crewSetupOf's command line: the config, the kind, the window's host, the build
// by its absolute path (bin) as the command its hooks and its MCP server run, never a bare autodoc
// a PATH could make another (its config reaches it through $AUTODOC_CONFIG in the agent's
// environment), its folder, the workspace's when it may write there, and --mail-via mcp (the window registers the session with the mail_via
// it is answered), and --no-agent-server where the window can't run an agent's own server
// (CanRunAgentServers); and, when the window can say them, the words of the agent's command
// (--command-words, a JSON list: the words the agent's own command line shows anyway). Never an
// environment value of the profile's.
func CrewSetupArgs(config, kind, dir, workspace, bin string, command []string) ([]string, error) {
	args := []string{}
	if config != "" {
		args = append(args, "--config", config)
	}
	args = append(args, "crew", "setup", "--kind", kind, "--host", crew.HostWindow,
		"--autodoc", ShellQuote(bin), "--agent-dir", dir)
	if workspace != "" {
		args = append(args, "--workspace", workspace)
	}
	if !CanRunAgentServers {
		args = append(args, "--no-agent-server")
	}
	if len(command) > 0 {
		words, err := json.Marshal(command)
		if err != nil {
			return nil, err
		}
		args = append(args, "--command-words", string(words))
	}
	return append(args, "--mail-via", "mcp"), nil
}

// askSetup runs kind's setup for the agent folder dir under environ off the loop, told the workspace's
// folder (workspace; "" when the agent may not write there) and the words of its command (command; nil when the window can't say them), as the crew host runs its calls (its
// registration's too), every start: its answer depends on the folder, the profile's env, the
// command and the build, so none is kept for another start. then runs on the loop with it. A
// test's seams may replace the run (agentSeams.SetupRun).
func (a *Agents) askSetup(kind, dir, workspace string, command, environ []string, then func(crew.Setup, error)) {
	run := a.seams.SetupRun()
	if run == nil {
		bin, config := a.AgentBin(), a.agentConfig // read on the loop
		run = func(kind, dir, workspace string, command, environ []string) (crew.Setup, error) {
			return CrewSetupOf(bin, config, kind, dir, workspace, command, environ)
		}
	}
	a.Crew.Go(func(context.Context) any {
		s, err := run(kind, dir, workspace, command, environ)
		return setupAnswer{s, err}
	}, func(v any) {
		ans, _ := v.(setupAnswer)
		then(ans.s, ans.err)
	})
}

// setupAnswer is a crew start's setup, carried from off the loop.
type setupAnswer struct {
	s   crew.Setup
	err error
}
