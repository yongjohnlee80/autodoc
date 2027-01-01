package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// THE INSTALLED AUTODOC, RUN. The stand-in is this test binary, started with installedStandInEnv
// naming a folder that scripts it: it records the arguments it was given, then prints the folder's
// stdout and stderr and exits with its exit, or hangs when the folder says so. A file named for the
// mode asked for (stdout--ensure, exit--restart: modeOf) is read in place of the plain one.

const installedStandInEnv = "AUTODOC_TEST_INSTALLED"

// installedChildEnv marks the process the stand-in leaves behind when its folder has a child file:
// it holds the stand-in's stdout and stderr for childHolds, longer than a cell allows a run.
const (
	installedChildEnv = "AUTODOC_TEST_INSTALLED_CHILD"
	childHolds        = 25 * time.Second
)

// standInAutodoc is the stand-in's main: dir scripts it.
func standInAutodoc(dir string) int {
	argv, _ := json.Marshal(os.Args[1:])
	f, err := os.OpenFile(filepath.Join(dir, "argv"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 97
	}
	_, _ = f.Write(append(argv, '\n'))
	_ = f.Close()
	if err := os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 97
	}
	if _, err := os.Stat(filepath.Join(dir, "child")); err == nil && os.Getenv(installedChildEnv) == "" {
		cmd := exec.Command(os.Args[0]) // a process of its own that keeps its pipes
		cmd.Env = append(os.Environ(), installedChildEnv+"=1")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		_ = cmd.Start()
	}
	if os.Getenv(installedChildEnv) != "" {
		time.Sleep(childHolds)
		return 0
	}
	if _, err := os.Stat(filepath.Join(dir, "hang")); err == nil {
		time.Sleep(time.Hour) // until its context ends it
	}
	mode := modeOf(os.Args[1:])
	if _, err := os.Stat(filepath.Join(dir, "hang"+mode)); err == nil {
		time.Sleep(time.Hour) // until its context ends it
	}
	if _, err := os.Stat(filepath.Join(dir, "wait"+mode)); err == nil { // until the cell has done what this run is said to do
		for i := 0; i < 1500; i++ {
			if _, err := os.Stat(filepath.Join(dir, "go"+mode)); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	if os.Remove(filepath.Join(dir, "cutoff")) == nil { // ended from outside, this once
		return 58
	}
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name+mode))
		if err != nil {
			b, _ = os.ReadFile(filepath.Join(dir, name))
		}
		return b
	}
	_, _ = os.Stdout.Write(read("stdout"))
	_, _ = os.Stderr.Write(read("stderr"))
	code, _ := strconv.Atoi(strings.TrimSpace(string(read("exit")))) // none: 0
	return code
}

// modeOf is what a run of the installed autodoc is asked for: its first flag after --config's, or
// the one after --print-daemon.
func modeOf(args []string) string {
	if len(args) > 1 && args[0] == "--config" {
		args = args[2:]
	}
	if len(args) > 1 && args[0] == "--print-daemon" {
		args = args[1:]
	}
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

// scriptedAutodoc is an installed autodoc that is the stand-in, scripted by files, and its folder.
func scriptedAutodoc(t *testing.T, config string, files map[string]string) (installedAutodoc, string) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return installedAutodoc{bin: exe, config: config, env: append(os.Environ(), installedStandInEnv+"="+dir)}, dir
}

// ranWith is each run's arguments, in order; nil when the stand-in never ran.
func ranWith(t *testing.T, dir string) [][]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "argv"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var runs [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var argv []string
		if err := json.Unmarshal([]byte(line), &argv); err != nil {
			t.Fatalf("the stand-in recorded %q: %v", line, err)
		}
		runs = append(runs, argv)
	}
	return runs
}

func runCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

const printedLine = `{"address":"/run/a folder/s.sock","store_id":"store-1","engine":"postgres","schema":"kb","instance":"run-a","pid":7,"version":"v1.2.3","protocol":55,"min_protocol":12}` + "\n"

var printedFound = client.Found{Address: "/run/a folder/s.sock", StoreID: "store-1", Engine: "postgres", Schema: "kb", Instance: "run-a"}

// TestTheInstalledAutodocNamesTheDaemon: the daemon to dial is what --print-daemon --ensure prints,
// read whole: its address, its store, its engine and schema, and its run. The config goes before
// the mode when there is one, as one argument whatever its path holds; with none, no --config is
// given, so the binary reads its own default.
func TestTheInstalledAutodocNamesTheDaemon(t *testing.T) {
	config := filepath.Join(t.TempDir(), "a folder", "config.toml")
	a, dir := scriptedAutodoc(t, config, map[string]string{"stdout": printedLine})
	got, err := a.daemon(runCtx(t))
	if err != nil || got != printedFound {
		t.Fatalf("daemon() = %+v, %v; want %+v", got, err, printedFound)
	}
	if runs, want := ranWith(t, dir), [][]string{{"--config", config, "--print-daemon", "--ensure"}}; !reflect.DeepEqual(runs, want) {
		t.Errorf("the installed autodoc was run with %q, want %q", runs, want)
	}

	a, dir = scriptedAutodoc(t, "", map[string]string{"stdout": printedLine})
	if _, err := a.daemon(runCtx(t)); err != nil {
		t.Fatal(err)
	}
	if runs, want := ranWith(t, dir), [][]string{{"--print-daemon", "--ensure"}}; !reflect.DeepEqual(runs, want) {
		t.Errorf("with no config the installed autodoc was run with %q, want %q", runs, want)
	}
}

// TestARunThatWasCutOffIsMadeOnceMore: a run that ended in failure without a word was ended by something
// else, and is made again, once: one that fails with its reason is not, nor is one that is cut off twice.
func TestARunThatWasCutOffIsMadeOnceMore(t *testing.T) {
	a, dir := scriptedAutodoc(t, "", map[string]string{"stdout": printedLine, "cutoff": ""})
	if got, err := a.daemon(runCtx(t)); err != nil || got != printedFound {
		t.Errorf("daemon() after a run that was cut off = %+v, %v; want %+v", got, err, printedFound)
	}
	if runs := ranWith(t, dir); len(runs) != 2 {
		t.Errorf("the installed autodoc ran %d times, want twice", len(runs))
	}
	for name, c := range map[string]struct {
		files map[string]string
		runs  int
	}{
		"with its reason": {map[string]string{"stderr": "autodoc: no\n", "exit": "1"}, 1},
		"without a word":  {map[string]string{"exit": "1"}, 2},
	} {
		a, dir := scriptedAutodoc(t, "", c.files)
		var failed *runError
		if _, err := a.daemon(runCtx(t)); !errors.As(err, &failed) || failed.code != 1 {
			t.Errorf("daemon() of an autodoc that fails %s = %v, want its failure", name, err)
		}
		if runs := ranWith(t, dir); len(runs) != c.runs {
			t.Errorf("an autodoc that fails %s ran %d times, want %d", name, len(runs), c.runs)
		}
	}
}

// TestTheInstalledAutodocIsRunFromAPathThatHoldsSpaces: the binary is run by its path as it is,
// never through a shell.
func TestTheInstalledAutodocIsRunFromAPathThatHoldsSpaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a link to this test binary needs a privilege on Windows")
	}
	a, dir := scriptedAutodoc(t, "", map[string]string{"stdout": printedLine})
	link := filepath.Join(t.TempDir(), "my programs", "autodoc")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(a.bin, link); err != nil {
		t.Fatal(err)
	}
	a.bin = link
	if got, err := a.daemon(runCtx(t)); err != nil || got != printedFound {
		t.Fatalf("daemon() through %q = %+v, %v; want %+v", link, got, err, printedFound)
	}
	if runs := ranWith(t, dir); len(runs) != 1 {
		t.Errorf("the installed autodoc ran %d times, want once", len(runs))
	}
}

// TestTheInstalledAutodocsFailureIsItsOwnWords: a run that fails answers what the binary said on
// stderr, whole and alone: it is the other program's word for why no daemon can be had, and the
// user reads it as it is. A run that succeeds and prints no daemon is a failure too.
func TestTheInstalledAutodocsFailureIsItsOwnWords(t *testing.T) {
	said := "autodoc: config: invalid: line 3: expected a value\nautodoc: see the configuration guide"
	a, _ := scriptedAutodoc(t, "", map[string]string{"stderr": said + "\n", "exit": "1", "stdout": printedLine})
	got, err := a.daemon(runCtx(t))
	var failed *runError
	if !errors.As(err, &failed) || failed.code != 1 || err.Error() != said || got != (client.Found{}) {
		t.Fatalf("daemon() of a run that failed = %+v, %v; want no daemon and the binary's own words", got, err)
	}
	for name, printed := range map[string]string{"nothing": "", "another line": "unix\t/run/s.sock\n", "no address": `{"instance":"run-a"}` + "\n"} {
		a, _ := scriptedAutodoc(t, "", map[string]string{"stdout": printed})
		if got, err := a.daemon(runCtx(t)); err == nil || !strings.Contains(err.Error(), "printed no daemon") {
			t.Errorf("daemon() of a run that printed %s = %+v, %v; want it refused", name, got, err)
		}
	}
}

// TestARestartThroughTheInstalledAutodoc: the restart names the run and this build's protocol,
// and the binary's two answers that are not failures are told apart from one: another run holds
// the store, and that build does not serve the protocol. After either, nothing was stopped. With
// no run to name, the binary is not run at all.
func TestARestartThroughTheInstalledAutodoc(t *testing.T) {
	want := [][]string{{"--print-daemon", "--restart", "--instance", "run-old", "--serves", strconv.FormatInt(rpc.Protocol, 10)}}
	a, dir := scriptedAutodoc(t, "", map[string]string{"stdout": printedLine})
	if got, err := a.restart(runCtx(t), "run-old"); err != nil || got != printedFound {
		t.Fatalf("restart() = %+v, %v; want the daemon that serves afterwards", got, err)
	}
	if runs := ranWith(t, dir); !reflect.DeepEqual(runs, want) {
		t.Errorf("the installed autodoc was run with %q, want %q", runs, want)
	}
	for _, answers := range []string{printedLine, strings.Replace(printedLine, `"instance":"run-a"`, `"instance":""`, 1)} {
		a, _ := scriptedAutodoc(t, "", map[string]string{"stdout": answers})
		if got, err := a.restart(runCtx(t), "run-a"); !errors.Is(err, errNotRestarted) || got != (client.Found{}) {
			t.Errorf("restart() that printed %s for the run it was to stop = %+v, %v; want errNotRestarted", answers, got, err)
		}
	}
	for _, c := range []struct {
		exit string
		is   error
	}{{"2", client.ErrInstanceChanged}, {"3", errCannotServe}} {
		a, _ := scriptedAutodoc(t, "", map[string]string{"exit": c.exit, "stderr": "autodoc: restart: why\n", "stdout": printedLine})
		got, err := a.restart(runCtx(t), "run-old")
		if !errors.Is(err, c.is) || !strings.Contains(err.Error(), "restart: why") || got != (client.Found{}) {
			t.Errorf("restart() of a run that exited %s = %+v, %v; want %v with the binary's words", c.exit, got, err, c.is)
		}
	}
	a, _ = scriptedAutodoc(t, "", map[string]string{"exit": "1", "stderr": "autodoc: restart: the old one has not stopped\n"})
	var failed *runError
	if _, err := a.restart(runCtx(t), "run-old"); !errors.As(err, &failed) || errors.Is(err, client.ErrInstanceChanged) || errors.Is(err, errCannotServe) {
		t.Errorf("restart() of a run that failed otherwise: %v, want its own failure", err)
	}
	a, dir = scriptedAutodoc(t, "", map[string]string{"stdout": printedLine})
	if _, err := a.restart(runCtx(t), ""); err == nil {
		t.Error("a restart that names no run was made")
	}
	if runs := ranWith(t, dir); runs != nil {
		t.Errorf("a restart that names no run ran the installed autodoc: %q", runs)
	}
}

// TestTheInstalledRangeIsReadFromTheBinary: the protocols the installed build serves are read
// from the binary itself, with no daemon, as its catalog says them. A binary that says none is
// not guessed at.
func TestTheInstalledRangeIsReadFromTheBinary(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.toml")
	a, dir := scriptedAutodoc(t, config, map[string]string{"stdout": `{"protocol":57,"min_protocol":12,"verbs":[],"errors":[]}` + "\n"})
	oldest, newest, err := a.protocols(runCtx(t))
	if err != nil || oldest != 12 || newest != 57 {
		t.Fatalf("protocols() = %d to %d, %v; want 12 to 57", oldest, newest, err)
	}
	if runs, want := ranWith(t, dir), [][]string{{"--config", config, "--contracts", "sys.hello"}}; !reflect.DeepEqual(runs, want) {
		t.Errorf("the installed autodoc was run with %q, want %q", runs, want)
	}
	for name, printed := range map[string]string{"nothing": "", "no range": `{"verbs":[]}`, "no oldest": `{"protocol":57}`, "words": "autodoc v1.2.3\n"} {
		a, _ := scriptedAutodoc(t, "", map[string]string{"stdout": printed})
		if oldest, newest, err := a.protocols(runCtx(t)); err == nil {
			t.Errorf("protocols() of a binary that printed %s = %d to %d, want it refused", name, oldest, newest)
		}
	}
	a, _ = scriptedAutodoc(t, "", map[string]string{"exit": "2", "stderr": "flag provided but not defined: -contracts\n"})
	if _, _, err := a.protocols(runCtx(t)); err == nil || !strings.Contains(err.Error(), "not defined") {
		t.Errorf("protocols() of a binary without the mode: %v, want its own words", err)
	}
}

// TestACancelledRunEndsTheInstalledAutodoc: the caller gives up while the binary is at work: the
// answer is the cancellation, and the binary's process is gone.
func TestACancelledRunEndsTheInstalledAutodoc(t *testing.T) {
	a, dir := scriptedAutodoc(t, "", map[string]string{"hang": ""})
	ctx, cancel := context.WithCancel(runCtx(t))
	done := make(chan error, 1)
	go func() { _, err := a.daemon(ctx); done <- err }()
	var pid int64
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(filepath.Join(dir, "pid")); err == nil && len(b) > 0 {
			if pid, err = strconv.ParseInt(string(b), 10, 64); err == nil {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the stand-in did not start")
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("a cancelled run: %v, want the cancellation", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a cancelled run did not end")
	}
	if !client.WaitGone(runCtx(t), pid, 20*time.Second) {
		t.Errorf("the installed autodoc (pid %d) runs on after its run was cancelled", pid)
	}
}

// TestARunEndsWithItsProcessNotItsPipes: the installed autodoc leaves a process behind that holds
// its stdout and stderr. A run that ended well answers what it printed, one that failed answers its
// own words, and one that is cancelled ends: none waits for the process left behind.
func TestARunEndsWithItsProcessNotItsPipes(t *testing.T) {
	soon := func(t *testing.T, began time.Time) {
		t.Helper()
		if took := time.Since(began); took > childHolds/2 {
			t.Errorf("the run took %s, want it ended with its process", took)
		}
	}
	t.Run("ended well", func(t *testing.T) {
		a, _ := scriptedAutodoc(t, "", map[string]string{"child": "", "stdout": printedLine})
		began := time.Now()
		if got, err := a.daemon(runCtx(t)); err != nil || got != printedFound {
			t.Errorf("daemon() = %+v, %v; want %+v", got, err, printedFound)
		}
		soon(t, began)
	})
	t.Run("failed", func(t *testing.T) {
		a, _ := scriptedAutodoc(t, "", map[string]string{"child": "", "stderr": "autodoc: why\n", "exit": "1"})
		began := time.Now()
		var failed *runError
		if _, err := a.daemon(runCtx(t)); !errors.As(err, &failed) || failed.text != "autodoc: why" {
			t.Errorf("daemon() of a run that failed: %v, want its own words", err)
		}
		soon(t, began)
	})
	t.Run("cancelled", func(t *testing.T) {
		a, _ := scriptedAutodoc(t, "", map[string]string{"child": "", "hang": ""})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		began := time.Now()
		if _, err := a.daemon(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("daemon() past its deadline: %v, want the deadline", err)
		}
		soon(t, began)
	})
}

// TestAnAutodocThatIsNotInstalledSaysSo: with no binary at the path, the answer is that it is
// not there, which the caller turns into how to install it; it is not a failed run.
func TestAnAutodocThatIsNotInstalledSaysSo(t *testing.T) {
	a := installedAutodoc{bin: filepath.Join(t.TempDir(), "absent", "autodoc")}
	_, err := a.daemon(runCtx(t))
	var failed *runError
	if err == nil || errors.As(err, &failed) || !errors.Is(err, errNotInstalled) {
		t.Fatalf("daemon() with no binary: %v, want that it is not installed", err)
	}
	if _, _, err := a.protocols(runCtx(t)); !errors.Is(err, errNotInstalled) {
		t.Errorf("protocols() with no binary: %v, want that it is not installed", err)
	}
	if _, err := a.version(runCtx(t)); err == nil {
		t.Error("version() with no binary answered one")
	}
}
