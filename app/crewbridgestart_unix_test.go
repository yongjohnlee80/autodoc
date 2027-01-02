//go:build unix

package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/crew"
)

// standInBridge is a shell script in a bridge's place, and what it counts its starts in.
func standInBridge(t *testing.T, body string) (dir string, argv []string, starts func() int) {
	t.Helper()
	dir = t.TempDir()
	count := filepath.Join(dir, "starts")
	script := filepath.Join(dir, "bridge")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho x >>'"+count+"'\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir, []string{"/bin/sh", script}, func() int {
		b, _ := os.ReadFile(count)
		return strings.Count(string(b), "x")
	}
}

// endBridge ends a stand-in that runs on.
func endBridge(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Errorf("the bridge %d: %v", pid, err)
	}
	_, _ = syscall.Wait4(pid, nil, 0, nil)
}

// TestABridgeIsStartedOnceItSaysSo: the launcher answers when the bridge has said that it is up, and
// the bridge runs on.
func TestABridgeIsStartedOnceItSaysSo(t *testing.T) {
	t.Parallel()
	dir, argv, starts := standInBridge(t, "sleep 0.3; touch \"$0.up\"; printf 1 >&3; exec 3>&-; exec sleep 60")
	pid, logPath, err := detachBridge(dir, "agy", "s1", argv, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	defer endBridge(t, pid)
	if _, err := os.Stat(argv[1] + ".up"); err != nil {
		t.Error("the launcher answered before the bridge was up")
	}
	if _, want := bridgeFiles(dir, "agy", "s1"); logPath != want || starts() != 1 {
		t.Errorf("its log is %q, started %d times", logPath, starts())
	}
}

// TestABridgeThatCouldNotBeLoadedIsStartedAgain, up to bridgeTries times, and the last one's reason is
// the launcher's.
func TestABridgeThatCouldNotBeLoadedIsStartedAgain(t *testing.T) {
	t.Parallel()
	const fails = "echo 'error while loading shared libraries: libX11.so.6' >&2; exit 127"
	dir, argv, starts := standInBridge(t, `[ "$(wc -l <"$(dirname "$0")/starts")" -ge 3 ] || { `+fails+"; }\nprintf 1 >&3; exec 3>&-; exec sleep 60")
	pid, _, err := detachBridge(dir, "agy", "s1", argv, os.Environ())
	if err != nil {
		t.Fatalf("the third start was to do: %v", err)
	}
	endBridge(t, pid)
	if n := starts(); n != 3 {
		t.Errorf("started %d times, want 3", n)
	}

	dir, argv, starts = standInBridge(t, fails)
	if _, _, err := detachBridge(dir, "agy", "s1", argv, os.Environ()); err == nil || !strings.Contains(err.Error(), "libX11.so.6") || strings.Count(err.Error(), "libX11") != 1 {
		t.Errorf("one that never loads: %v", err)
	}
	if n := starts(); n != bridgeTries {
		t.Errorf("started %d times, want %d", n, bridgeTries)
	}
}

// TestABridgeThatEndsAtOnceIsAnError with what it said, and is not tried again: it would end again. So
// is one that says nothing for too long, which is left running.
func TestABridgeThatEndsAtOnceIsAnError(t *testing.T) {
	t.Parallel()
	dir, argv, starts := standInBridge(t, "echo 'autodoc: no language server' >&2; exit 1")
	_, logPath := bridgeFiles(dir, "agy", "s1")
	if err := os.WriteFile(logPath, []byte("a line of an earlier start\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := detachBridge(dir, "agy", "s1", argv, os.Environ())
	if err == nil || !strings.Contains(err.Error(), "no language server") || strings.Contains(err.Error(), "earlier") || starts() != 1 {
		t.Errorf("started %d times: %v", starts(), err)
	}

	dir, argv, _ = standInBridge(t, `echo $$ >"$(dirname "$0")/pid"; exec sleep 60`)
	_, logPath = bridgeFiles(dir, "agy", "s1")
	if _, err := startBridge(logPath, argv, os.Environ(), 500*time.Millisecond); err == nil || !strings.Contains(err.Error(), "has not said") {
		t.Errorf("one that says nothing: %v", err)
	}
	var pid int
	b, _ := os.ReadFile(filepath.Join(dir, "pid"))
	if _, err := fmt.Sscan(string(b), &pid); err != nil {
		t.Fatal(err)
	}
	endBridge(t, pid)
}

// TestNoBridgeIsStartedInASandbox: where agy's language server doesn't answer, the command starts nothing,
// fails, and says what to do.
func TestNoBridgeIsStartedInASandbox(t *testing.T) {
	d := newCrewDaemon(t)
	path := d.agentOfKind("tifa", "agent-1", "store-1", crew.KindAgy)
	ls := httptest.NewServer(http.NotFoundHandler())
	gone := strings.TrimPrefix(ls.URL, "http://")
	ls.Close()
	t.Chdir(agentFolder(path))
	for k, v := range map[string]string{"AUTODOC_TEST_MAIN": "1", "AUTODOC_CREW_CONTEXT": path, "ANTIGRAVITY_LS_ADDRESS": gone,
		"ANTIGRAVITY_CSRF_TOKEN": "token", "ANTIGRAVITY_CONVERSATION_ID": "conv"} {
		t.Setenv(k, v)
	}
	var out, errOut strings.Builder
	if code := crewBridgeMain(context.Background(), []string{"--agy"}, &out, &errOut); code != 1 || out.Len() != 0 || !strings.Contains(errOut.String(), "outside the sandbox") {
		t.Errorf("exit %d, %q, %q", code, out.String(), errOut.String())
	}
	if logs, _ := filepath.Glob(filepath.Join(bridgeDir(path, agentFolder(path)), "agy-bridge-*")); len(logs) != 0 {
		t.Errorf("a bridge was started: %v", logs)
	}
}

// TestABridgeNobodyWaitsForSaysNothing: with no launcher's pipe as descriptor 3, whatever 3 is stays as it is.
func TestABridgeNobodyWaitsForSaysNothing(t *testing.T) {
	t.Setenv(bridgeUpEnv, "1")
	var before, after syscall.Stat_t
	errBefore := syscall.Fstat(bridgeUpFD, &before)
	if errBefore == nil && before.Mode&syscall.S_IFMT == syscall.S_IFIFO {
		t.Skip("descriptor 3 is a pipe of the test's own")
	}
	bridgeUp(bridgeRuns)
	if err := syscall.Fstat(bridgeUpFD, &after); (err == nil) != (errBefore == nil) || before.Ino != after.Ino {
		t.Errorf("descriptor 3 was %v, and is %v", errBefore, err)
	}
	if _, set := os.LookupEnv(bridgeUpEnv); set {
		t.Error("the launcher's variable is set still")
	}
}

// TestTheRealBridgeSaysItIsUp: autodoc itself, as the launcher starts it, holds the session's lock once the
// launcher has answered; a second one finds it running, and is no failure.
func TestTheRealBridgeSaysItIsUp(t *testing.T) {
	d := newCrewDaemon(t)
	path := d.agentOfKind("tifa", "agent-1", "store-1", crew.KindAgy)
	c, err := readSessionContext(path)
	if err != nil {
		t.Fatal(err)
	}
	ls := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(ls.Close)
	t.Chdir(agentFolder(path))
	for k, v := range map[string]string{"AUTODOC_TEST_MAIN": "1", "AUTODOC_CREW_CONTEXT": path, "ANTIGRAVITY_LS_ADDRESS": strings.TrimPrefix(ls.URL, "http://"),
		"ANTIGRAVITY_CSRF_TOKEN": "token", "ANTIGRAVITY_CONVERSATION_ID": "conv"} {
		t.Setenv(k, v)
	}
	dir := bridgeDir(path, agentFolder(path))
	pid := 0
	for i := range 2 {
		var out, errOut strings.Builder
		if code := crewBridgeMain(context.Background(), []string{"--agy"}, &out, &errOut); code != 0 {
			t.Fatalf("start %d: exit %d, %s", i+1, code, errOut.String())
		}
		if i == 0 {
			if _, err := fmt.Sscanf(out.String(), "the agy bridge runs in the background (pid %d)", &pid); err != nil {
				t.Fatalf("%q: %v", out.String(), err)
			}
			defer endBridge(t, pid)
			if unlock, err := lockBridge(dir, "agy", c.Session); err == nil {
				unlock()
				t.Error("the launcher answered, and the bridge does not hold its lock")
			}
		} else if out.String() != "this session's agy bridge is already running\n" {
			t.Errorf("a second start says %q", out.String())
		}
	}
}
