package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/rpc"
)

// configSharing writes a config with its own socket and state directory over the store in data.
func configSharing(t *testing.T, sock, state, data string) string {
	t.Helper()
	body := fmt.Sprintf("[server]\nsocket = %q\nstate_dir = %q\ndata_dir = %q\n[follow]\npoll_interval = \"50ms\"\n", sock, state, data)
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func printEndpoint(t *testing.T, cfg string) string {
	t.Helper()
	var out bytes.Buffer
	if err := runPrintEndpoint(context.Background(), cfg, false, &out); err != nil {
		t.Fatalf("--print-endpoint: %v", err)
	}
	return out.String()
}

// TestPrintEndpointNamesTheConfiguredSocket: with nothing serving the store, the endpoint is the
// config's own socket, as one line a client parses.
func TestPrintEndpointNamesTheConfiguredSocket(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	if got := printEndpoint(t, configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))); got != "unix\t"+sock+"\n" {
		t.Errorf("--print-endpoint = %q", got)
	}
}

// TestASecondConfigFindsTheStoresDaemon: two configs over one store, with their own sockets and
// state directories: the second's clients find the daemon the first started, through the store's
// lease-info, and call it there, never spawning a second daemon into the lease.
func TestASecondConfigFindsTheStoresDaemon(t *testing.T) {
	dir := short(t)
	data := filepath.Join(dir, "data")
	a, b := ipc.ScratchAddr(dir, "a.sock"), ipc.ScratchAddr(dir, "b.sock")
	cfgA := configSharing(t, a, filepath.Join(dir, "state-a"), data)
	cfgB := configSharing(t, b, filepath.Join(dir, "state-b"), data)
	start(t, cfgA, a)
	if got := printEndpoint(t, cfgB); got != "unix\t"+a+"\n" {
		t.Errorf("--print-endpoint for the second config = %q, want the first daemon's %s", got, a)
	}
	var out bytes.Buffer
	if err := runCall(context.Background(), cfgB, "workspace.list", "", &out); err != nil {
		t.Fatalf("--call through the second config: %v", err)
	}
	if _, err := os.Stat(b); !os.IsNotExist(err) {
		t.Errorf("a second daemon was started on %s: %v", b, err)
	}
}

// TestALeaseInfoNotBelievedLeavesTheConfiguredSocket: a lease-info whose address answers nothing,
// or names another store, is not believed: the endpoint is the config's own socket.
func TestALeaseInfoNotBelievedLeavesTheConfiguredSocket(t *testing.T) {
	dir := short(t)
	data := filepath.Join(dir, "data")
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfg := configSharing(t, sock, filepath.Join(dir, "state"), data)
	storePath := filepath.Join(data, "autodoc.db")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := store.Identity(storePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, li := range []store.LeaseInfo{
		{StoreID: id, Addr: ipc.ScratchAddr(dir, "dead.sock"), Instance: "gone"},
		{StoreID: "another-store", Addr: ipc.ScratchAddr(dir, "other.sock"), Instance: "x"},
	} {
		if err := store.WriteLeaseInfo(storePath, li); err != nil {
			t.Fatal(err)
		}
		if got := printEndpoint(t, cfg); !strings.HasSuffix(got, "\t"+sock+"\n") {
			t.Errorf("with lease-info %+v: --print-endpoint = %q, want the configured %s", li, got, sock)
		}
	}
}

// TestALiveDaemonOfAnotherStoreIsNotTakenForThisOne: a lease-info naming a socket where a daemon
// does answer, but for another store, or as another process than the record's, is not believed.
func TestALiveDaemonOfAnotherStoreIsNotTakenForThisOne(t *testing.T) {
	dir := short(t)
	a := ipc.ScratchAddr(dir, "a.sock")
	start(t, configSharing(t, a, filepath.Join(dir, "state-a"), filepath.Join(dir, "data-a")), a)
	live, err := store.ReadLeaseInfo(filepath.Join(dir, "data-a", "autodoc.db"))
	if err != nil {
		t.Fatalf("the daemon wrote no lease-info: %v", err)
	}
	data := filepath.Join(dir, "data-b")
	sock := ipc.ScratchAddr(dir, "b.sock")
	cfg := configSharing(t, sock, filepath.Join(dir, "state-b"), data)
	storePath := filepath.Join(data, "autodoc.db")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := store.Identity(storePath)
	if err != nil {
		t.Fatal(err)
	}
	for name, li := range map[string]store.LeaseInfo{
		"another store's daemon": {StoreID: id, Addr: a, Instance: live.Instance},
	} {
		if err := store.WriteLeaseInfo(storePath, li); err != nil {
			t.Fatal(err)
		}
		if got := printEndpoint(t, cfg); !strings.HasSuffix(got, "\t"+sock+"\n") {
			t.Errorf("%s: --print-endpoint = %q, want the configured %s", name, got, sock)
		}
	}
	// the first daemon's own store, with a record naming another process: not believed either
	storeA := filepath.Join(dir, "data-a", "autodoc.db")
	wrong := live
	wrong.Instance = "someone-else"
	if err := store.WriteLeaseInfo(storeA, wrong); err != nil {
		t.Fatal(err)
	}
	cfgA2 := configSharing(t, filepath.Join(dir, "a2.sock"), filepath.Join(dir, "state-a2"), filepath.Join(dir, "data-a"))
	if got := printEndpoint(t, cfgA2); !strings.HasSuffix(got, "\t"+filepath.Join(dir, "a2.sock")+"\n") {
		t.Errorf("a record naming another process: --print-endpoint = %q", got)
	}
}

// TestAConfigWithAnotherStoreOnTheSameSocketIsRefused: a config that changed its data_dir but kept
// its socket finds another store's daemon there. Neither --print-endpoint, --ensure nor --call
// takes it for its own: each refuses with the mismatch, so nothing reads or writes the old store.
func TestAConfigWithAnotherStoreOnTheSameSocketIsRefused(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	start(t, configSharing(t, sock, filepath.Join(dir, "state-a"), filepath.Join(dir, "data-a")), sock)
	cfgB := configSharing(t, sock, filepath.Join(dir, "state-b"), filepath.Join(dir, "data-b"))
	var mm *client.StoreMismatchError
	var out bytes.Buffer
	if err := runPrintEndpoint(context.Background(), cfgB, false, &out); !errors.As(err, &mm) {
		t.Errorf("--print-endpoint over another store's daemon: %v (printed %q), want a store mismatch", err, out.String())
	}
	if err := runPrintEndpoint(context.Background(), cfgB, true, &out); !errors.As(err, &mm) {
		t.Errorf("--print-endpoint --ensure over another store's daemon: %v, want a store mismatch", err)
	}
	if err := runCall(context.Background(), cfgB, "workspace.list", "", &out); !errors.As(err, &mm) {
		t.Errorf("--call over another store's daemon: %v, want a store mismatch", err)
	}
}

// TestAFreshMachineServes: with no state, data or config directory yet, --print-endpoint --ensure
// starts the daemon (its log and the store's directory are made by the modes that write them, not by
// resolving the paths), and --call is answered by it.
func TestAFreshMachineServes(t *testing.T) {
	home := t.TempDir()
	run := short(t)
	env := []string{"XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_STATE_HOME=" + filepath.Join(home, "state"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_RUNTIME_DIR=" + run}
	sock := ipc.ScratchAddr(run, "autodoc.sock")
	code, out := runMain(t, env, "--print-endpoint", "--ensure")
	if code != 0 || out != "unix\t"+sock+"\n" {
		t.Fatalf("--print-endpoint --ensure: exit %d, %q", code, out)
	}
	t.Cleanup(func() { runMain(t, env, "--call", "sys.shutdown") })
	if code, out := runMain(t, env, "--call", "workspace.list"); code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("--call workspace.list: exit %d, %q", code, out)
	}
	for _, f := range []string{filepath.Join(home, "state", "autodoc", "serve.log"), filepath.Join(home, "data", "autodoc", "autodoc.db")} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// TestModesResolveOnlyTheirPaths: a state directory that cannot be used (under a regular file)
// stops neither --compact, which reads the store alone, nor --print-endpoint without --ensure, which
// reads the socket and the store; --ensure, which writes the daemon's log there, is refused.
func TestModesResolveOnlyTheirPaths(t *testing.T) {
	dir := short(t)
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sock := ipc.ScratchAddr(dir, "a.sock")
	cfg := filepath.Join(dir, "config.toml")
	conf := fmt.Sprintf("[server]\nsocket = %q\nstate_dir = %q\ndata_dir = %q\n", sock, filepath.Join(file, "state"), filepath.Join(dir, "data"))
	if err := os.WriteFile(cfg, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runCompact(context.Background(), cfg, &out); err != nil || !strings.HasPrefix(out.String(), "compacted ") {
		t.Errorf("--compact with an unusable state directory: %v, %q", err, out.String())
	}
	out.Reset()
	if err := runPrintEndpoint(context.Background(), cfg, false, &out); err != nil || out.String() != "unix\t"+sock+"\n" {
		t.Errorf("--print-endpoint with an unusable state directory: %v, %q", err, out.String())
	}
	if err := runPrintEndpoint(context.Background(), cfg, true, &out); err == nil {
		t.Error("--print-endpoint --ensure started a daemon with no state directory to log in")
	}
}

// THE DAEMON, DESCRIBED (--print-daemon): what another program needs to dial the daemon serving
// this config's store and know it for the one it was told about.

// printedDaemon runs --print-daemon and reads its one line.
func printedDaemon(t *testing.T, cfg string, ensure bool) daemonJSON {
	t.Helper()
	var out bytes.Buffer
	if err := runPrintDaemon(context.Background(), cfg, ensure, &out); err != nil {
		t.Fatalf("--print-daemon: %v", err)
	}
	if n := strings.Count(out.String(), "\n"); n != 1 || !strings.HasSuffix(out.String(), "\n") {
		t.Fatalf("--print-daemon printed %q, want one line", out.String())
	}
	var d daemonJSON
	dec := json.NewDecoder(&out)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		t.Fatalf("--print-daemon printed %q: %v", out.String(), err)
	}
	return d
}

// TestPrintDaemonDescribesTheStoresDaemon: the line is the daemon as its own hello describes it,
// at the address it answers on, for a config whose path holds a space, and for a second config of
// the same store whose own socket nothing listens on.
func TestPrintDaemonDescribesTheStoresDaemon(t *testing.T) {
	dir := short(t)
	a, b := ipc.ScratchAddr(dir, "a.sock"), ipc.ScratchAddr(dir, "b.sock")
	state, data := filepath.Join(dir, "state"), filepath.Join(dir, "data")
	spaced := filepath.Join(t.TempDir(), "a folder", "config.toml")
	if err := os.MkdirAll(filepath.Dir(spaced), 0o700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("[server]\nsocket = %q\nstate_dir = %q\ndata_dir = %q\n[follow]\npoll_interval = \"50ms\"\n", a, state, data)
	if err := os.WriteFile(spaced, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	start(t, spaced, a)
	info, err := rpc.Probe(context.Background(), ipc.Network, a)
	if err != nil {
		t.Fatal(err)
	}
	want := daemonJSON{Address: a, StoreID: info.StoreID, Engine: info.Engine, Schema: info.Schema, Instance: info.Instance,
		PID: info.PID, Version: info.Version, Protocol: rpc.Protocol, MinProtocol: rpc.MinProtocol}
	if info.Instance == "" || info.StoreID == "" || info.PID == 0 {
		t.Fatalf("the daemon's own hello names no run, store or process: %+v", info)
	}
	if got := printedDaemon(t, spaced, false); got != want {
		t.Errorf("--print-daemon = %+v, want %+v", got, want)
	}
	if got := printedDaemon(t, configSharing(t, b, state, data), false); got != want {
		t.Errorf("--print-daemon for the store's second config = %+v, want the first daemon %+v", got, want)
	}
}

// TestPrintDaemonWithNoDaemonPrintsNothing: with nothing serving the store there is no daemon to
// describe: the mode fails, saying so, and prints no line a caller could take for one. A daemon
// serving another store on the socket is refused as --print-endpoint refuses it.
func TestPrintDaemonWithNoDaemonPrintsNothing(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfg := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	var out bytes.Buffer
	err := runPrintDaemon(context.Background(), cfg, false, &out)
	if err == nil || !strings.Contains(err.Error(), "no daemon serves this store") || out.Len() != 0 {
		t.Errorf("--print-daemon with nothing serving: %q, %v; want nothing printed and the reason", out.String(), err)
	}
	start(t, configSharing(t, sock, filepath.Join(dir, "state-other"), filepath.Join(dir, "data-other")), sock)
	var mismatch *client.StoreMismatchError
	if err := runPrintDaemon(context.Background(), cfg, false, &out); !errors.As(err, &mismatch) || out.Len() != 0 {
		t.Errorf("--print-daemon over another store's daemon: %q, %v; want nothing printed and a store mismatch", out.String(), err)
	}
}

// TestPrintDaemonThroughTheBinary: the mode as a program runs it. --ensure starts the daemon and
// prints it; a restart that names another run exits 2 and one into a protocol
// this build does not serve exits 3, each leaving the daemon the run it was; a restart that names
// the daemon's own run replaces it, and the line printed is the new run's.
func TestPrintDaemonThroughTheBinary(t *testing.T) {
	dir := short(t)
	// a socket of its own, not the user's default: on Windows that is one pipe for every home
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfg := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	run := func(args ...string) (int, string) {
		t.Helper()
		return runMain(t, nil, append([]string{"--config", cfg}, args...)...)
	}
	described := func(out string) daemonJSON {
		t.Helper()
		var d daemonJSON
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("printed %q: %v", out, err)
		}
		return d
	}
	code, out := run("--print-daemon", "--ensure")
	if code != 0 {
		t.Fatalf("--print-daemon --ensure: exit %d, %q", code, out)
	}
	t.Cleanup(func() { run("--call", "sys.shutdown") })
	first := described(out)
	if first.Address != sock || first.Instance == "" || first.Protocol != rpc.Protocol || first.MinProtocol != rpc.MinProtocol {
		t.Fatalf("--print-daemon --ensure printed %+v, want the daemon at %s", first, sock)
	}
	if code, out := run("--print-daemon"); code != 0 || described(out) != first {
		t.Errorf("--print-daemon after --ensure: exit %d, %q; want the same daemon %+v", code, out, first)
	}
	proto := fmt.Sprint(rpc.Protocol)
	if code, out := run("--print-daemon", "--restart", "--instance", "a-run-that-is-gone", "--serves", proto); code != 2 || !strings.Contains(out, "not the run asked about") {
		t.Errorf("a restart that names another run: exit %d, %q; want 2 and the reason", code, out)
	}
	if code, out := run("--print-daemon", "--restart", "--instance", first.Instance, "--serves", fmt.Sprint(rpc.Protocol+1)); code != 3 || !strings.Contains(out, "does not serve") {
		t.Errorf("a restart into a protocol this build does not serve: exit %d, %q; want 3 and the reason", code, out)
	}
	if code, out := run("--print-daemon"); code != 0 || described(out) != first {
		t.Fatalf("after two restarts that were refused: exit %d, %q; want the first daemon %+v still", code, out, first)
	}
	code, out = run("--print-daemon", "--restart", "--instance", first.Instance, "--serves", proto)
	if code != 0 {
		t.Fatalf("a restart that names the daemon's run: exit %d, %q", code, out)
	}
	second := described(out)
	if second.Instance == "" || second.Instance == first.Instance || second.Address != sock || second.StoreID != first.StoreID {
		t.Errorf("the restart printed %+v, want another run of the same store at %s (was %+v)", second, sock, first)
	}
}

// TestASessionFindsItsDaemonThroughPrintDaemon: a program that runs on this binary's daemon asks
// --print-daemon where it is, and its session takes the daemon that line names (client.UseFinder):
// what the mode prints is what the session checks its hello against. The program starts no daemon
// itself. When the daemon is replaced, the next connect finds the one that serves by then.
func TestASessionFindsItsDaemonThroughPrintDaemon(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "s.sock")
	cfg := configSharing(t, sock, filepath.Join(dir, "state"), filepath.Join(dir, "data"))
	first := start(t, cfg, sock)
	var finds int
	find := func(ctx context.Context) (client.Found, error) {
		finds++
		var out bytes.Buffer
		if err := runPrintDaemon(ctx, cfg, false, &out); err != nil {
			return client.Found{}, err
		}
		var d daemonJSON
		if err := json.Unmarshal(out.Bytes(), &d); err != nil {
			return client.Found{}, err
		}
		return client.Found{Address: d.Address, StoreID: d.StoreID, Engine: d.Engine, Schema: d.Schema, Instance: d.Instance}, nil
	}
	session := client.NewSession("", nil).As("standin").UseFinder(find).NoOlder()
	defer session.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := session.Connect(ctx); err != nil {
		t.Fatalf("connecting to the daemon --print-daemon named: %v", err)
	}
	before, err := rpc.Probe(ctx, ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	if session.Instance() != before.Instance || session.StoreID() != before.StoreID || session.Address() != sock || session.CanSpawn() {
		t.Fatalf("the session is on run %q of store %q at %s (starts daemons: %v); want the daemon's own %q, %q, %s, and no",
			session.Instance(), session.StoreID(), session.Address(), session.CanSpawn(), before.Instance, before.StoreID, sock)
	}
	if _, err := session.Call(ctx, "workspace.list"); err != nil {
		t.Fatalf("a call on the session: %v", err)
	}

	// the daemon is replaced, as a restart by another program replaces it
	first.stop()
	start(t, cfg, sock)
	if err := session.Connect(ctx); err != nil {
		t.Fatalf("connecting after the daemon was replaced: %v", err)
	}
	after, err := rpc.Probe(ctx, ipc.Network, sock)
	if err != nil {
		t.Fatal(err)
	}
	if after.Instance == before.Instance || session.Instance() != after.Instance {
		t.Errorf("after the replacement the session is on run %q; the daemon is %q, and was %q", session.Instance(), after.Instance, before.Instance)
	}
	if finds < 2 {
		t.Errorf("the daemon was found %d times over two connects, want again at each", finds)
	}
}
