package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/proctree"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// THE INSTALLED AUTODOC, as a program that runs on its daemon runs it
// (docs/decisions/search.md#restarting-the-daemon-as-another-build). Where the daemon is, a
// restart of it, and what the installed build serves are that binary's own answers: such a program
// never finds, starts or stops a daemon by rules of its own, so the two stay in step however far
// apart their versions are.

// installedAutodoc is the autodoc at bin, run with config ("" for the binary's own default). Each
// method is one run of it. ctx ends the process. A run that fails answers a *runError, whose text
// is what the binary said on stderr. With no binary there it is errNotInstalled; one that cannot be
// started otherwise answers exec's own error.
type installedAutodoc struct {
	bin, config string
	// env is the environment the binary runs in; nil is this process's
	env []string
	// cutOff is told of each run for the daemon that is made once more; nil tells no one
	cutOff func()
}

// errNotInstalled is no autodoc at the path it was to be run from.
var errNotInstalled = errors.New("autodoc is not installed there")

// errCannotServe is a restart refused before anything was stopped: the installed build, the one
// that would start, does not serve this program's protocol.
var errCannotServe = errors.New("the installed autodoc does not serve this program's protocol")

// errNotRestarted is a restart after which the run that was to be stopped still serves.
var errNotRestarted = errors.New("the backend asked about still serves: it was not restarted")

// --print-daemon's exits that are answers and not failures of the run (app's print-daemon mode).
const (
	exitInstanceChanged = 2 // another run holds the store: nothing was stopped
	exitCannotServe     = 3 // that build does not serve the protocol asked for: nothing was stopped
)

// runPipeWait bounds the wait for a run's output once its process has ended or been stopped.
const runPipeWait = 2 * time.Second

// runError is a run of the installed autodoc that ended in failure: its exit code, and what it
// said.
type runError struct {
	code int
	text string
}

func (e *runError) Error() string {
	if e.text == "" {
		return fmt.Sprintf("autodoc exited with %d and said nothing", e.code)
	}
	return e.text
}

// run runs the binary with args, after --config when there is one, and answers its stdout.
func (a installedAutodoc) run(ctx context.Context, args ...string) ([]byte, error) {
	if a.config != "" {
		args = append([]string{"--config", a.config}, args...)
	}
	cmd := proctree.NoWindow(exec.CommandContext(ctx, a.bin, args...))
	cmd.Env = a.env
	// a process the binary started may hold its pipes open after it has ended: the run ends all the
	// same, with what the binary itself printed
	cmd.WaitDelay = runPipeWait
	var said bytes.Buffer
	cmd.Stderr = &said
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out, nil
	case errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil:
		return out, nil // it ended well; only its pipes outlived it
	case ctx.Err() != nil:
		return nil, ctx.Err() // ended with its context: the process was killed, and its exit says nothing
	case errors.As(err, &exit):
		return nil, &runError{code: exit.ExitCode(), text: strings.TrimSpace(said.String())}
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, exec.ErrNotFound): // Unix's answer, and Windows'
		return nil, fmt.Errorf("%w: %w", errNotInstalled, err)
	}
	return nil, err
}

// printedDaemon is --print-daemon's line, as far as a session reads it.
type printedDaemon struct {
	Address  string `json:"address"`
	StoreID  string `json:"store_id"`
	Engine   string `json:"engine"`
	Schema   string `json:"schema"`
	Instance string `json:"instance"`
}

// foundOf reads --print-daemon's line.
func foundOf(out []byte) (client.Found, error) {
	var d printedDaemon
	if err := json.Unmarshal(bytes.TrimSpace(out), &d); err != nil || d.Address == "" {
		return client.Found{}, fmt.Errorf("autodoc --print-daemon printed no daemon: %q", strings.TrimSpace(string(out)))
	}
	return client.Found{Address: d.Address, StoreID: d.StoreID, Engine: d.Engine, Schema: d.Schema, Instance: d.Instance}, nil
}

// daemon is --print-daemon --ensure: the daemon to dial, started when none answers, found by that
// binary's own rules, restart handoffs and the store check included. A run that ends in failure with
// no word is made once more: with --ensure a second finds what the first began. It is a session's finder
// (client.Session.UseFinder).
func (a installedAutodoc) daemon(ctx context.Context) (client.Found, error) {
	out, err := a.run(ctx, "--print-daemon", "--ensure")
	var ended *runError
	if errors.As(err, &ended) && ended.text == "" { // it gives its reason when it fails: something else ended it
		if a.cutOff != nil {
			a.cutOff()
		}
		out, err = a.run(ctx, "--print-daemon", "--ensure")
	}
	if err != nil {
		return client.Found{}, err
	}
	return foundOf(out)
}

// restart is --print-daemon --restart --instance instance --serves rpc.Protocol: the daemon that
// is the run instance stops, and the installed build starts in its place, when that build serves
// this program's protocol. It answers the daemon that serves afterwards. An empty instance is an
// error before any run: a restart stops a named run or nothing. client.ErrInstanceChanged (another
// run holds the store by now) and errCannotServe: nothing was stopped. An answer that names the run
// that was to be stopped, or none, is no restart, whatever the exit said (errNotRestarted).
func (a installedAutodoc) restart(ctx context.Context, instance string) (client.Found, error) {
	if instance == "" {
		return client.Found{}, errors.New("a restart names the backend's run, and none was given")
	}
	out, err := a.run(ctx, "--print-daemon", "--restart", "--instance", instance, "--serves", strconv.FormatInt(rpc.Protocol, 10))
	var failed *runError
	switch {
	case err == nil:
		found, err := foundOf(out)
		if err == nil && (found.Instance == "" || found.Instance == instance) {
			return client.Found{}, errNotRestarted
		}
		return found, err
	case errors.As(err, &failed) && failed.code == exitInstanceChanged:
		return client.Found{}, fmt.Errorf("%w (%s)", client.ErrInstanceChanged, failed.text)
	case errors.As(err, &failed) && failed.code == exitCannotServe:
		return client.Found{}, fmt.Errorf("%w (%s)", errCannotServe, failed.text)
	}
	return client.Found{}, err
}

// protocols is the installed build's own range, oldest and newest, read from the binary with no
// daemon: `autodoc --contracts sys.hello`, whose catalog says both.
func (a installedAutodoc) protocols(ctx context.Context) (oldest, newest int64, err error) {
	out, err := a.run(ctx, "--contracts", "sys.hello")
	if err != nil {
		return 0, 0, err
	}
	var catalog struct {
		Protocol    int64 `json:"protocol"`
		MinProtocol int64 `json:"min_protocol"`
	}
	if err := json.Unmarshal(out, &catalog); err != nil || catalog.Protocol == 0 || catalog.MinProtocol == 0 {
		return 0, 0, errors.New("autodoc --contracts sys.hello printed no protocol range")
	}
	return catalog.MinProtocol, catalog.Protocol, nil
}

// version is what the installed autodoc says its version is: what a question names as installed.
func (a installedAutodoc) version(ctx context.Context) (string, error) {
	out, err := a.run(ctx, "--version")
	if err != nil {
		return "", err
	}
	return versionSaid(out)
}
