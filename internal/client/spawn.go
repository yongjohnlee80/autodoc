package client

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/yongjohnlee80/autodoc/internal/proctree"
	"github.com/yongjohnlee80/autodoc/internal/userperm"
)

// SpawnServe starts this executable's `--serve` detached from the TUI (its own session, so it
// outlives the terminal), appending its output to serve.log in the state directory, and returns the
// log's path. It makes the state directory first: the daemon's log is the first thing written there.
// ProfileEnv is the switch that runs a memory monitor in the process that reads it
// (AUTODOC_PROFILE=DIR): app's --profile, for a wrapper.
const ProfileEnv = "AUTODOC_PROFILE"

// serveEnv is the environment a spawned daemon starts with: the caller's, without ProfileEnv. A
// monitor owns its directory, so a daemon inheriting the caller's switch would contend for the
// caller's directory and fail to start; a daemon is profiled by starting --serve with --profile or
// the variable itself.
func serveEnv(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		if name, _, _ := strings.Cut(kv, "="); name != ProfileEnv {
			out = append(out, kv)
		}
	}
	return out
}

func SpawnServe(configPath, stateDir string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	cmd, f, logPath, err := serveCmd(exe, configPath, stateDir)
	if err != nil {
		return "", err
	}
	if err := proctree.StartDetached(cmd); err != nil {
		_ = f.Close()
		return "", err
	}
	go func() {
		_ = cmd.Wait()
		_ = f.Close()
	}()
	return logPath, nil
}

// serveCmd is exe's `--serve` with more arguments after it, ready to start: its output appended to
// serve.log in stateDir (made when it is not there), which is f, closed by the caller.
func serveCmd(exe, configPath, stateDir string, more ...string) (cmd *exec.Cmd, f *os.File, logPath string, err error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, nil, "", err
	}
	logPath = filepath.Join(stateDir, "serve.log")
	if f, err = openServeLog(logPath); err != nil {
		return nil, nil, "", err
	}
	args := []string{"--serve"}
	if configPath != "" {
		args = append(args, "--config", configPath)
	}
	cmd = exec.Command(exe, append(args, more...)...)
	cmd.Env = serveEnv(os.Environ())
	cmd.Stdout, cmd.Stderr = f, f
	return cmd, f, logPath, nil
}

// openServeLog opens the daemon's log at path to append to it, private to this user on every OS
// (internal/userperm: it holds what the daemon logged): made private when new, and one there that
// isn't (an earlier version's, made 0600, which on Windows took its folder's access list) replaced
// by a private copy of itself first. The private create's handle shares nothing on Windows, and the
// log is read while the daemon writes it, so it is then opened again as any log is; its access list
// stays the private one.
func openServeLog(path string) (*os.File, error) {
	if err := privateLog(path); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
}

// privateLog makes the log at path private to this user: a new one empty, one that isn't private
// replaced by a private copy (its lines kept), one that is left as it is. One another process holds
// open so that it can't be read now (userperm.ErrInUse: on Windows, the daemon writing it) is left
// to be appended to; any other failure to read it is the open's error.
func privateLog(path string) error {
	f, err := userperm.CreatePrivate(path)
	if err == nil {
		return f.Close()
	}
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	r, err := userperm.OpenPrivate(path)
	switch {
	case err == nil:
		return r.Close()
	case errors.Is(err, userperm.ErrInUse):
		return nil
	case !errors.Is(err, userperm.ErrExposed):
		return err
	}
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	t, err := userperm.CreatePrivateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := t.Name()
	_, werr := t.Write(old)
	if cerr := t.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		_ = os.Remove(tmp)
	}
	return werr
}
