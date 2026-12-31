package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/yongjohnlee80/golib/logger"
	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/server/rpc/msgpackrpc"

	"github.com/yongjohnlee80/autodoc/core/config"
	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/internal/client"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/internal/userperm"
	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui"
)

// syncBuf is a daemon's output, read while it writes.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type daemon struct {
	t      *testing.T
	sock   string
	out    *syncBuf
	cancel context.CancelFunc
	done   chan error
}

// short is a temporary directory with a path short enough for a unix socket.
func short(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ad")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

// writeConfig writes a configuration (a socket, and state as both the state and the data
// directory, so the store is state/autodoc.db) plus extra TOML, and puts the workspaces
// (name=root) in the store before the daemon opens it.
func writeConfig(t *testing.T, sock, state, extra string, workspaces ...string) string {
	t.Helper()
	body := fmt.Sprintf("[server]\nsocket = %q\nstate_dir = %q\ndata_dir = %q\n[follow]\npoll_interval = \"50ms\"\n%s\n", sock, state, state, extra)
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(workspaces) > 0 {
		if err := os.MkdirAll(state, 0o700); err != nil {
			t.Fatal(err)
		}
		db, err := store.Open(context.Background(), filepath.Join(state, config.StoreName))
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range workspaces {
			name, root, _ := strings.Cut(w, "=")
			if _, err := db.AddWorkspace(context.Background(), name, root, nil, nil); err != nil && !errors.Is(err, store.ErrTaken) {
				t.Fatal(err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// skipOnPipes skips a cell about a socket's file: a named pipe has none, and goes with its last handle.
func skipOnPipes(t *testing.T) {
	t.Helper()
	if ipc.Network != "unix" {
		t.Skip("about a socket file left on disk: a named pipe leaves none")
	}
}

// probeOn is rpc.ProbeOn at sock, bounded: a named pipe whose one instance is taken and never
// accepted answers a dial with "busy" for as long as the dial's context lasts, so an unbounded probe
// would outlast every deadline its caller keeps.
func probeOn(sock string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return rpc.ProbeOn(ctx, ipc.Network, sock)
}

// start runs runServe on cfg and waits until it answers, or until it returns (wait false: return
// at once with the handle).
func start(t *testing.T, cfg, sock string) *daemon { return startAs(t, cfg, sock, testBuild) }

// startAs is start, as build b.
func startAs(t *testing.T, cfg, sock string, b build) *daemon { return startWith(t, cfg, sock, b, "") }

// startWith is startAs with level as --log-level ("" for the config's).
func startWith(t *testing.T, cfg, sock string, b build, level logger.Severity) *daemon {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	d := &daemon{t: t, sock: sock, out: &syncBuf{}, cancel: cancel, done: make(chan error, 1)}
	go func() { d.done <- runServe(ctx, cfg, d.out, b, nil, level) }()
	t.Cleanup(func() { d.stop() })
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := probeOn(sock); err == nil {
			return d
		}
		select {
		case err := <-d.done:
			t.Fatalf("runServe returned: %v\n%s", err, d.out)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the daemon did not answer\n%s", d.out)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (d *daemon) stop() {
	d.cancel()
	select {
	case err := <-d.done:
		if err != nil && !errors.Is(err, context.Canceled) {
			d.t.Errorf("runServe: %v", err)
		}
		d.done <- nil
	case <-time.After(10 * time.Second):
		d.t.Error("the daemon did not stop")
	}
}

func dial(t *testing.T, sock string) *golibrpc.Client {
	t.Helper()
	cli, err := golibrpc.Dial(context.Background(), sock, msgpackrpc.New(nil), golibrpc.ClientNetwork(ipc.Network), golibrpc.WithConnDialer(ipc.RPCDialer))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	if _, err := cli.Call(context.Background(), "sys.hello", map[string]any{"protocol": rpc.Protocol}); err != nil {
		t.Fatal(err)
	}
	return cli
}

func call(t *testing.T, cli *golibrpc.Client, method string, params ...any) any {
	t.Helper()
	res, err := cli.Call(context.Background(), method, params...)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return res
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestServesAndCleansUp: the socket is 0600 while it serves, and gone after.
func TestServesAndCleansUp(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "a.sock")
	d := start(t, writeConfig(t, sock, filepath.Join(dir, "state"), "", "kb="+t.TempDir()), sock)
	if err := socketIsPrivate(t, sock); err != nil {
		t.Fatalf("the daemon's endpoint is not private to this user: %v", err)
	}
	if got := call(t, dial(t, sock), "workspace.list").([]any); len(got) != 1 || got[0].(map[string]any)["state"] != "ready" {
		t.Errorf("workspaces %v", got)
	}
	d.stop()
	if _, err := os.Stat(sock); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket is still there: %v", err)
	}
}

// TestSecondDaemonIsRefused: a second --serve on a served endpoint says so and serves nothing; the
// first keeps serving on its socket.
func TestSecondDaemonIsRefused(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "a.sock")
	cfg := writeConfig(t, sock, filepath.Join(dir, "state"), "", "kb="+t.TempDir())
	start(t, cfg, sock)
	err := runServe(context.Background(), cfg, io.Discard, testBuild, nil, "")
	if !errors.Is(err, errAlreadyServing) {
		t.Fatalf("a second daemon: %v", err)
	}
	if _, err := probeOn(sock); err != nil {
		t.Errorf("the first daemon stopped answering: %v", err)
	}
}

// TestStaleSocketIsReplaced: a socket file nothing answers on (a crashed daemon's) is taken over.
func TestStaleSocketIsReplaced(t *testing.T) {
	skipOnPipes(t)
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = ln.Close() // the file stays, and nothing listens
	start(t, writeConfig(t, sock, filepath.Join(dir, "state"), "", "kb="+t.TempDir()), sock)
}

// TestSuccessorsSocketIsLeft: a daemon shutting down removes the socket only while it is its own.
func TestSuccessorsSocketIsLeft(t *testing.T) {
	skipOnPipes(t)
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "a.sock")
	d := start(t, writeConfig(t, sock, filepath.Join(dir, "state"), "", "kb="+t.TempDir()), sock)
	// a successor took the path over (as after a stale-socket takeover)
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(sock, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	d.stop()
	if _, err := os.Stat(sock); err != nil {
		t.Errorf("the successor's socket was removed: %v", err)
	}
}

// TestSecondDaemonOnTheStoreFindsTheFirst: a second daemon on another endpoint over the same store
// does not start: the store's lease is the daemon's, for every workspace in it. Its lease-info names
// the first daemon's endpoint, which answers as that store's daemon, so the second says where the
// store is served and exits as having nothing to do.
func TestSecondDaemonOnTheStoreFindsTheFirst(t *testing.T) {
	dir := short(t)
	state := filepath.Join(dir, "state")
	a := ipc.ScratchAddr(dir, "a.sock")
	start(t, writeConfig(t, a, state, "", "kb="+t.TempDir()), a)
	b := ipc.ScratchAddr(dir, "b.sock")
	err := runServe(context.Background(), writeConfig(t, b, state, ""), io.Discard, testBuild, nil, "")
	if !errors.Is(err, errAlreadyServing) || !strings.Contains(err.Error(), a) {
		t.Fatalf("a second daemon over the store: %v, want errAlreadyServing naming %s", err, a)
	}
	if _, err := os.Stat(b); !os.IsNotExist(err) {
		t.Errorf("the second daemon left its socket: %v", err)
	}
}

// TestSecondDaemonDoesNotTrustAMismatchedLeaseInfo: a lease-info naming another process than the
// one that answers is not believed: the second daemon is refused by the lease, as before.
func TestSecondDaemonDoesNotTrustAMismatchedLeaseInfo(t *testing.T) {
	dir := short(t)
	state := filepath.Join(dir, "state")
	a := ipc.ScratchAddr(dir, "a.sock")
	start(t, writeConfig(t, a, state, "", "kb="+t.TempDir()), a)
	storePath := filepath.Join(state, "autodoc.db")
	li, err := store.ReadLeaseInfo(storePath)
	if err != nil {
		t.Fatalf("the first daemon wrote no lease-info: %v", err)
	}
	li.Instance = "someone-else"
	if err := store.WriteLeaseInfo(storePath, li); err != nil {
		t.Fatal(err)
	}
	b := ipc.ScratchAddr(dir, "b.sock")
	err = runServe(context.Background(), writeConfig(t, b, state, ""), io.Discard, testBuild, nil, "")
	if !errors.Is(err, store.ErrBusy) {
		t.Fatalf("a second daemon over a mismatched lease-info: %v, want store.ErrBusy", err)
	}
}

// TestWorkspaceVerbs: workspaces are added, renamed and removed while the daemon runs, and the
// store keeps them across a restart; the files of a removed workspace stay.
func TestWorkspaceVerbs(t *testing.T) {
	dir := short(t)
	state, sock := filepath.Join(dir, "state"), ipc.ScratchAddr(dir, "s.sock")
	cfg := writeConfig(t, sock, state, "")
	d := start(t, cfg, sock)
	cli := dial(t, sock)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "kestrel.md"), []byte("# Kestrel\n\nhovering\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	added := call(t, cli, "workspace.add", "kb", root).(map[string]any)
	if added["name"] != "kb" || added["state"] != "ready" || fmt.Sprint(added["include"]) != "[**/*.md **/*.txt **/*.yaml **/*.yml]" {
		t.Errorf("workspace.add = %+v", added)
	}
	eventually(t, "the added workspace indexed", func() bool {
		st := call(t, cli, "index.status", "kb").(map[string]any)
		return st["docs"] == int64(1) && st["pending_jobs"] == int64(0)
	})
	var re *golibrpc.Error
	for name, c := range map[string]struct {
		params []any
		code   int64
	}{
		"a taken name":           {[]any{"kb", t.TempDir()}, rpc.CodeConflict},
		"a taken root":           {[]any{"other", root}, rpc.CodeConflict},
		"a root that is no dir":  {[]any{"f", filepath.Join(root, "kestrel.md")}, golibrpc.CodeInvalidParams},
		"a root that is missing": {[]any{"m", filepath.Join(root, "missing")}, golibrpc.CodeInvalidParams},
		"a relative root":        {[]any{"r", "notes"}, golibrpc.CodeInvalidParams},
		"a name with a slash":    {[]any{"a/b", t.TempDir()}, golibrpc.CodeInvalidParams},
	} {
		if _, err := cli.Call(context.Background(), "workspace.add", c.params...); !errors.As(err, &re) || re.Code != c.code {
			t.Errorf("%s: %v, want code %d", name, err, c.code)
		}
	}
	idOf := func(name string) int64 { // workspace.list's id for name, 0 when it is not listed
		for _, w := range call(t, cli, "workspace.list").([]any) {
			if m := w.(map[string]any); m["name"] == name {
				id, _ := m["id"].(int64)
				return id
			}
		}
		return 0
	}
	id := idOf("kb")
	if id <= 0 {
		t.Fatalf("workspace.list's id for kb: %d, want the store's id", id)
	}
	call(t, cli, "workspace.rename", "kb", "knowledge")
	if got := idOf("knowledge"); got != id {
		t.Errorf("the id after a rename: %d, want the same %d (a record keyed on it must not split)", got, id)
	}
	if _, err := cli.Call(context.Background(), "index.status", "kb"); !errors.As(err, &re) || re.Code != rpc.CodeNoSuchWorkspace {
		t.Errorf("the old name after a rename: %v, want NoSuchWorkspace", err)
	}
	res := call(t, cli, "search.query", "knowledge", "kestrel").(map[string]any)
	if hits := res["hits"].([]any); len(hits) != 1 {
		t.Errorf("the renamed workspace's index: %d hits, want 1", len(hits))
	}
	if _, err := cli.Call(context.Background(), "workspace.rename", "nope", "x"); !errors.As(err, &re) || re.Code != rpc.CodeNoSuchWorkspace {
		t.Errorf("renaming no workspace: %v", err)
	}
	second := t.TempDir()
	call(t, cli, "workspace.add", "notes", second)
	d.stop()
	d = start(t, cfg, sock)
	cli = dial(t, sock)
	var names []string
	for _, w := range call(t, cli, "workspace.list").([]any) {
		names = append(names, w.(map[string]any)["name"].(string))
	}
	if fmt.Sprint(names) != "[knowledge notes]" {
		t.Errorf("after a restart: %v, want [knowledge notes]", names)
	}
	call(t, cli, "workspace.remove", "knowledge")
	if _, err := cli.Call(context.Background(), "search.query", "knowledge", "kestrel"); !errors.As(err, &re) || re.Code != rpc.CodeNoSuchWorkspace {
		t.Errorf("a removed workspace: %v, want NoSuchWorkspace", err)
	}
	if _, err := os.Stat(filepath.Join(root, "kestrel.md")); err != nil {
		t.Errorf("removing the workspace touched its files: %v", err)
	}
	d.stop()
	start(t, cfg, sock)
	cli = dial(t, sock)
	if ws := call(t, cli, "workspace.list").([]any); len(ws) != 1 || ws[0].(map[string]any)["name"] != "notes" {
		t.Errorf("after the remove and a restart: %+v", ws)
	}
}

// changed polls index.changes from since until want (op path, in any order) have all been seen.
func changed(t *testing.T, cli *golibrpc.Client, since int64, want ...string) int64 {
	t.Helper()
	cursor := since
	seen := map[string]bool{}
	eventually(t, fmt.Sprintf("changes %q", want), func() bool {
		res := call(t, cli, "index.changes", "kb", cursor, int64(100)).(map[string]any)
		cursor = res["cursor"].(int64)
		for _, c := range res["changes"].([]any) {
			m := c.(map[string]any)
			seen[m["op"].(string)+" "+m["path"].(string)] = true
		}
		for _, w := range want {
			if !seen[w] {
				return false
			}
		}
		return true
	})
	return cursor
}

// TestFollowsTheFiles: on a real root, an external write, an editor's atomic save (a temporary file
// renamed over the file), a delete, a move within the root and a populated directory moved in each
// reach the index, and index.changes reports them
// (docs/decisions/contract.md#the-index-follows-the-files).
func TestFollowsTheFiles(t *testing.T) {
	dir := short(t)
	root := t.TempDir()
	sock := ipc.ScratchAddr(dir, "a.sock")
	start(t, writeConfig(t, sock, filepath.Join(dir, "state"), "", "kb="+root), sock)
	cli := dial(t, sock)
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := call(t, cli, "index.status", "kb").(map[string]any)["cursor"].(int64)
	write("a.md", "one")
	c = changed(t, cli, c, "upsert a.md")
	write(".a.md.swp", "two")
	if err := os.Rename(filepath.Join(root, ".a.md.swp"), filepath.Join(root, "a.md")); err != nil {
		t.Fatal(err)
	}
	c = changed(t, cli, c, "upsert a.md")
	if err := os.Rename(filepath.Join(root, "a.md"), filepath.Join(root, "b.md")); err != nil {
		t.Fatal(err)
	}
	c = changed(t, cli, c, "delete a.md", "upsert b.md")
	if err := os.Remove(filepath.Join(root, "b.md")); err != nil {
		t.Fatal(err)
	}
	c = changed(t, cli, c, "delete b.md")
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "d", "e"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"d/x.md", "d/e/y.md"} {
		if err := os.WriteFile(filepath.Join(outside, p), []byte(p), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(filepath.Join(outside, "d"), filepath.Join(root, "d")); err != nil {
		t.Fatal(err)
	}
	changed(t, cli, c, "upsert d/x.md", "upsert d/e/y.md")
}

// TestWrittenLikeAnExternalEdit: a file written through doc.write and the same file written from
// outside index the same (docs/decisions/contract.md#autodocs-own-writes-take-the-same-path): the
// one engine path.
func TestWrittenLikeAnExternalEdit(t *testing.T) {
	dir := short(t)
	root := t.TempDir()
	sock := ipc.ScratchAddr(dir, "a.sock")
	start(t, writeConfig(t, sock, filepath.Join(dir, "state"), "", "kb="+root), sock)
	cli := dial(t, sock)
	body := "# Heron\n\ngrey heron #wader [[egret]]\n\n## Range\n\nmarshes\n"
	call(t, cli, "doc.write", "kb", "a/n.md", []byte(body), "")
	if err := os.MkdirAll(filepath.Join(root, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "b", "n.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	shape := func(path string) string {
		var parts []string
		for _, h := range call(t, cli, "search.query", "kb", "heron marshes grey", map[string]any{"paths": []any{filepath.Dir(path)}}).(map[string]any)["hits"].([]any) {
			m := h.(map[string]any)
			parts = append(parts, fmt.Sprintf("%v %v-%v %q", m["breadcrumb"], m["byte_start"], m["byte_end"], m["snippet"]))
		}
		for _, l := range call(t, cli, "graph.links", "kb", path).([]any) {
			m := l.(map[string]any)
			parts = append(parts, fmt.Sprintf("%v %v", m["raw"], m["kind"]))
		}
		return strings.Join(parts, " | ")
	}
	eventually(t, "both notes indexed", func() bool { return call(t, cli, "index.status", "kb").(map[string]any)["docs"] == int64(2) })
	if a, b := shape("a/n.md"), shape("b/n.md"); a != b || a == "" {
		t.Errorf("written:  %s\nexternal: %s", a, b)
	}
}

// ollama answers like an Ollama server with one embedding model: hashed-word vectors.
func ollama(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/tags", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]string{{"name": "tiny:latest", "model": "tiny:latest", "digest": "sha256:t"}}})
	})
	mux.HandleFunc("POST /api/embed", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Input []string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		var out [][]float32
		for _, s := range req.Input {
			v := make([]float32, 32)
			for _, word := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) }) {
				h := fnv.New32a()
				h.Write([]byte(word))
				v[h.Sum32()%32]++
			}
			out = append(out, v)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": out})
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// TestEmbeddingFromConfig: [embedding] names the provider, the daemon embeds with it, and search
// goes hybrid; a provider that cannot be set up leaves search lexical and says so in the log.
// TestEmbeddingProvidersFromTheStore: a provider added and chosen over the API is the one search
// embeds with, its key never read back and its calls counted; one that cannot be set up is
// refused and the one in use stays; the choice outlives the daemon.
func TestEmbeddingProvidersFromTheStore(t *testing.T) {
	dir := short(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "z.md"), []byte("zebra giraffe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := ollama(t)
	sock := ipc.ScratchAddr(dir, "a.sock")
	cfg := writeConfig(t, sock, filepath.Join(dir, "state"), "", "kb="+root)
	d := start(t, cfg, sock)
	cli := dial(t, sock)
	if res := call(t, cli, "search.query", "kb", "zebra", nil).(map[string]any); res["semantic"] != "off" {
		t.Fatalf("with no provider chosen, search is %v", res["semantic"])
	}
	added := call(t, cli, "embedding.add", map[string]any{"name": "local", "kind": "ollama", "base_url": srv.URL, "model": "tiny", "key": "unused-but-sealed"}).(map[string]any)
	if added["has_key"] != true || added["key"] != nil {
		t.Fatalf("embedding.add answered %v: want has_key, and no key", added)
	}
	call(t, cli, "embedding.use", "local")
	eventually(t, "the note semantic-ready under the chosen provider", func() bool {
		st := call(t, cli, "index.status", "kb").(map[string]any)
		e, ok := st["embeddings"].(map[string]any)
		return st["docs"] == int64(1) && ok && e["semantic"] == "ready" && e["pending"] == int64(0) &&
			e["model"] == "ollama|tiny|sha256:t|32"
	})
	res := call(t, cli, "search.query", "kb", "zebra lion", nil).(map[string]any)
	if res["mode_used"] != "hybrid" || len(res["hits"].([]any)) != 1 {
		t.Errorf("search %v", res)
	}
	eventually(t, "the calls counted in the provider's usage", func() bool {
		us := call(t, cli, "embedding.usage", "local", int64(7)).([]any)
		return len(us) == 1 && us[0].(map[string]any)["requests"].(int64) >= 1
	})
	if log := call(t, cli, "embedding.log", "local", int64(10)).([]any); len(log) == 0 || log[0].(map[string]any)["outcome"] != "ok" {
		t.Errorf("the provider's log: %v", log)
	}
	// the workspace's models: tiny, active, with the room its vectors take
	ms := call(t, cli, "index.models", "kb").([]any)
	if len(ms) != 1 || ms[0].(map[string]any)["name"] != "tiny" || ms[0].(map[string]any)["state"] != "active" ||
		ms[0].(map[string]any)["f32_bytes"] != int64(32*4) {
		t.Errorf("index.models: %v", ms)
	}
	// nothing is switching: nothing to cancel
	if _, err := cli.Call(context.Background(), "embedding.cancel_switch"); !isCode(err, golibrpc.CodeInvalidParams) {
		t.Errorf("cancel with no switch: %v, want invalid params", err)
	}
	// a context window: a number of tokens, in range
	for _, bad := range []any{"big", int64(1) << 40, int64(100)} {
		spec := map[string]any{"name": "wide", "kind": "ollama", "base_url": srv.URL, "model": "tiny", "context": bad}
		if _, err := cli.Call(context.Background(), "embedding.add", spec); !isCode(err, golibrpc.CodeInvalidParams) {
			t.Errorf("context %v: %v, want invalid params", bad, err)
		}
	}
	// one that cannot be set up is refused, and the one in use stays
	call(t, cli, "embedding.add", map[string]any{"name": "gone", "kind": "ollama", "base_url": "http://127.0.0.1:1", "model": "tiny"})
	if _, err := cli.Call(context.Background(), "embedding.use", "gone"); err == nil {
		t.Fatal("an unreachable provider was chosen")
	}
	ps := call(t, cli, "embedding.providers").(map[string]any)
	if ps["active"] != "local" || ps["error"] == "" || len(ps["providers"].([]any)) != 2 {
		t.Fatalf("after the refused choice: %v", ps)
	}
	// the choice outlives the daemon
	d.stop()
	start(t, cfg, sock)
	cli = dial(t, sock)
	if ps := call(t, cli, "embedding.providers").(map[string]any); ps["active"] != "local" {
		t.Fatalf("after a restart the provider in use is %v, want local", ps["active"])
	}
}

// testOptions is the build the tests run as, and testBuild the same build as the modes take it.
var (
	testOptions = Options{Version: "v0.0.0-test"}
	testBuild   = build{version: testOptions.Version}
)

// windowQuitsEnv, set to 1 in this binary run as autodoc (TestMain), has --gui's window quit once it
// has its first frame (Options.guiDrawn).
const windowQuitsEnv = "AUTODOC_TEST_WINDOW_QUITS"

// TestMain lets a test run this binary as autodoc: client.SpawnServe starts os.Executable(), which in a
// test is the test binary, so it runs Main when asked to.
func TestMain(m *testing.M) {
	// no late waker probes the host's tools (mise, codex) in a test; a test that wants one sets it
	lateWakers = nil
	if how := os.Getenv(badStandbyEnv); how != "" {
		badStandby(how) // a next daemon that never gets ready (standby_test.go)
	}
	if slices.Contains(os.Args, tui.SessionStateFlag) { // a session's process, whose environment is cleared
		_ = os.Setenv("AUTODOC_TEST_MAIN", "1") // for the autodoc it asks, this binary again
		code, _ := ProductSession(context.Background(), "standin", os.Args[1:], os.Stderr)
		os.Exit(code)
	}
	if os.Getenv("AUTODOC_TEST_MAIN") == "1" {
		// with the arguments the spawn gave: --serve --config <file>; or a cell's (runWindow)
		o := testOptions
		if os.Getenv(windowQuitsEnv) == "1" {
			o.guiDrawn = func(quit func()) { quit() } // the window quits once drawn
		}
		os.Exit(Main(context.Background(), os.Args[1:], o))
	}
	os.Exit(m.Run())
}

// TestSpawnServeStartsADetachedDaemon: --ui's spawn starts --serve in its own session, logging to
// serve.log (0600) in the state directory, and the daemon answers on the socket.
func TestSpawnServeStartsADetachedDaemon(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "a.sock")
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := writeConfig(t, sock, state, "", "kb="+t.TempDir())
	t.Setenv("AUTODOC_TEST_MAIN", "1")
	logPath, err := client.SpawnServe(cfg, state)
	if err != nil {
		t.Fatal(err)
	}
	if logPath != filepath.Join(state, "serve.log") {
		t.Errorf("log %q", logPath)
	}
	eventually(t, "the spawned daemon answering", func() bool {
		_, err := probeOn(sock)
		if err != nil {
			if b, _ := os.ReadFile(logPath); strings.Contains(string(b), "autodoc:") {
				t.Fatalf("the daemon failed: %s", b)
			}
		}
		return err == nil
	})
	cli := dial(t, sock)
	pid := call(t, cli, "sys.hello", map[string]any{"protocol": rpc.Protocol})
	p, _ := pid.(map[string]any)["pid"].(int64)
	// /proc/<pid>/stat's sixth field is the session id: Setsid made the daemon its own leader
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", p)); err == nil {
		rest := string(b)[strings.LastIndexByte(string(b), ')')+2:]
		if f := strings.Fields(rest); len(f) < 4 || f[3] != fmt.Sprint(p) {
			t.Errorf("the daemon is not its own session leader: stat %q, pid %d", rest, p)
		}
	}
	call(t, cli, "sys.shutdown")
	eventually(t, "the daemon gone", func() bool {
		_, err := probeOn(sock)
		return err != nil
	})
	if b, _ := os.ReadFile(logPath); !strings.Contains(string(b), "serving msgpack-RPC on "+sock) {
		t.Errorf("the log: %q", b)
	}
	// private as this OS keeps a file private; checked once the spawner lets its handle go, since
	// Windows opens a file to check it only while no one writes it
	var private error
	eventually(t, "serve.log let go", func() bool {
		f, err := userperm.OpenPrivate(logPath)
		if err == nil {
			_ = f.Close()
		}
		private = err
		return err == nil || errors.Is(err, userperm.ErrExposed)
	})
	if private != nil {
		t.Errorf("serve.log is not private to this user: %v", private)
	}
}

// TestServesWithoutAConfigFile: with no config file the daemon serves on the defaults (the socket
// in $XDG_RUNTIME_DIR, the store in $XDG_DATA_HOME, no workspace) and says how to add one, as
// AutoDB does.
func TestServesWithoutAConfigFile(t *testing.T) {
	dir := short(t)
	data := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", data)
	missing := filepath.Join(t.TempDir(), "config.toml")
	// with no config the daemon takes the default address. On Unix that is in the runtime folder set
	// above; a named pipe's is the user's own (ipc.DefaultAddr), which no folder isolates, so there the
	// cell runs only while no daemon holds it. The state and data folders are XDG's on every OS.
	sock := ipc.DefaultAddr(dir)
	if ipc.Network != "unix" {
		if _, err := probeOn(sock); err == nil {
			t.Skip("a daemon already holds this user's default pipe")
		}
	}
	d := start(t, missing, sock)
	if got := call(t, dial(t, d.sock), "workspace.list").([]any); len(got) != 0 {
		t.Errorf("workspaces %v", got)
	}
	if !strings.Contains(d.out.String(), "no workspace yet: add one in the TUI's workspace manager") {
		t.Errorf("the log says nothing of it:\n%s", d.out)
	}
	if _, err := os.Stat(filepath.Join(data, "autodoc", config.StoreName)); err != nil {
		t.Errorf("the store is not in $XDG_DATA_HOME/autodoc: %v", err)
	}
}

// TestOldIndexesAreNotedOnce: the per-workspace index files of earlier builds are named once, and
// left where they are.
func TestOldIndexesAreNotedOnce(t *testing.T) {
	state := t.TempDir()
	old := filepath.Join(state, "workspaces", "kb", "index.db")
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var first, second strings.Builder
	noteOldIndexes(state, "/data/autodoc.db", &first)
	noteOldIndexes(state, "/data/autodoc.db", &second)
	if !strings.Contains(first.String(), old) || !strings.Contains(first.String(), "no longer used") {
		t.Errorf("the first start: %q", first.String())
	}
	if second.String() != "" {
		t.Errorf("the second start says it again: %q", second.String())
	}
	if _, err := os.Stat(old); err != nil {
		t.Errorf("the old file is gone: %v", err)
	}
}

// isCode is err an rpc error of code.
func isCode(err error, code int64) bool {
	var re *golibrpc.Error
	return errors.As(err, &re) && re.Code == code
}

// TestInstalledVersionAsksTheBinary: the version a restart would start is the binary's own answer
// to --version (here the test binary, running Main). tui's own cells refuse a binary that answers
// otherwise.
func TestInstalledVersionAsksTheBinary(t *testing.T) {
	t.Setenv("AUTODOC_TEST_MAIN", "1")
	if v, err := tui.InstalledVersion(); err != nil || v != testOptions.Version {
		t.Fatalf("installed %q, %v; want %q", v, err, testOptions.Version)
	}
}

// TestCallPrintsTheResultAsJSON: --call dials the daemon, says hello, calls the verb with its JSON
// parameters (integers as integers, an options map), and prints the result as JSON, a file's
// content as text. A refusal is the daemon's code and message; parameters that are not a JSON
// array are refused before anything is dialled.
func TestCallPrintsTheResultAsJSON(t *testing.T) {
	dir := short(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "birds"), 0o755); err != nil {
		t.Fatal(err)
	}
	for p, body := range map[string]string{"birds/kestrel.md": "---\ntags: [raptor]\n---\n# Kestrel\n\nA small falcon that hovers.\n", "plan.md": "# Plan\n\nhover over the plan\n"} {
		if err := os.WriteFile(filepath.Join(root, p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sock := ipc.ScratchAddr(dir, "a.sock")
	cfg := writeConfig(t, sock, filepath.Join(dir, "state"), "", "kb="+root)
	start(t, cfg, sock)
	cli := dial(t, sock)
	eventually(t, "both notes indexed", func() bool {
		return call(t, cli, "index.status", "kb").(map[string]any)["docs"] == int64(2)
	})
	run := func(method, params string) (any, error) {
		t.Helper()
		var out bytes.Buffer
		if err := runCall(context.Background(), cfg, method, params, &out); err != nil {
			return nil, err
		}
		var v any
		if err := json.Unmarshal(out.Bytes(), &v); err != nil {
			t.Fatalf("%s printed no JSON: %v\n%s", method, err, out.String())
		}
		return v, nil
	}
	ws, err := run("workspace.list", "")
	if err != nil || len(ws.([]any)) != 1 || ws.([]any)[0].(map[string]any)["name"] != "kb" {
		t.Fatalf("workspace.list: %v, %v", ws, err)
	}
	// a path filter and a limit: the integer reaches the verb as one
	res, err := run("search.query", `["kb", "hover*", {"limit": 5, "paths": ["birds"]}]`)
	if err != nil {
		t.Fatal(err)
	}
	hits := res.(map[string]any)["hits"].([]any)
	if len(hits) != 1 || hits[0].(map[string]any)["path"] != "birds/kestrel.md" {
		t.Fatalf("search under birds/: %v", res)
	}
	if res, err = run("search.query", `["kb", "hover*", {"tags": ["raptor"]}]`); err != nil || len(res.(map[string]any)["hits"].([]any)) != 1 {
		t.Fatalf("search tagged raptor: %v, %v", res, err)
	}
	doc, err := run("doc.read", `["kb", "plan.md"]`)
	if err != nil || doc.(map[string]any)["content"] != "# Plan\n\nhover over the plan\n" {
		t.Fatalf("doc.read: %v, %v", doc, err)
	}
	var ce *CallError
	if _, err := run("search.query", `["nowhere", "x"]`); !errors.As(err, &ce) || ce.Code != rpc.CodeNoSuchWorkspace {
		t.Errorf("a workspace the daemon lacks: %v, want its code", err)
	}
	// as the binary exits: 0 with the result, 1 with the refusal as JSON on stderr, or the reason
	var stdout, stderr bytes.Buffer
	if code := callMain(context.Background(), cfg, "workspace.list", "", &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), `"name": "kb"`) {
		t.Errorf("callMain workspace.list: %d, %q, %q", code, stdout.String(), stderr.String())
	}
	stderr.Reset()
	if code := callMain(context.Background(), cfg, "search.query", `["nowhere", "x"]`, &stdout, &stderr); code != 1 ||
		strings.TrimSpace(stderr.String()) != `{"error":{"code":-32060,"message":"no such workspace"}}` {
		t.Errorf("callMain refused: %d, %q", code, stderr.String())
	}
	stderr.Reset()
	if code := callMain(context.Background(), cfg, "workspace.list", "{", &stdout, &stderr); code != 1 || !strings.HasPrefix(stderr.String(), "autodoc: --call") {
		t.Errorf("callMain bad parameters: %d, %q", code, stderr.String())
	}
	for _, bad := range []string{`{"kb": 1}`, `["kb"`, `["kb"] ["x"]`} {
		if _, err := run("workspace.list", bad); err == nil || !strings.Contains(err.Error(), "--call") {
			t.Errorf("parameters %s: %v, want refused", bad, err)
		}
	}
}

// TestACallDuringARestartSpawnsNothing: --call goes through the same Connect as the TUI, so while
// another process's restart handoff stands it only dials, and reaches the daemon that restart
// starts; nothing is spawned (no serve.log).
func TestACallDuringARestartSpawnsNothing(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "a.sock")
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := writeConfig(t, sock, state, "", "kb="+t.TempDir())
	requester := exec.Command("sleep", "60")
	if err := requester.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = requester.Process.Kill(); _ = requester.Wait() })
	if err := client.WriteHandoff(state, sock, int64(requester.Process.Pid)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AUTODOC_TEST_MAIN", "1") // a spawn would start a real daemon, logging to serve.log
	var out strings.Builder
	done := make(chan error, 1)
	go func() { done <- runCall(context.Background(), cfg, "workspace.list", "", &out) }()
	time.Sleep(time.Second)
	if _, err := os.Stat(filepath.Join(state, "serve.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("--call spawned a daemon during the restart: %v", err)
	}
	start(t, cfg, sock) // the requester's daemon
	if err := <-done; err != nil || !strings.Contains(out.String(), `"name": "kb"`) {
		t.Fatalf("--call: %v, %q", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(state, "serve.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("--call spawned a daemon: %v", err)
	}
}

// TestServeWaitsForAPredecessorClosing: a daemon started while the one before it is still closing
// the store (its lease held, its lease-info already gone, as a shutdown leaves them) waits for the
// lease and serves, instead of exiting and leaving the client that started it with no daemon. This
// is the reconnect after sys.shutdown a slow machine hits.
func TestServeWaitsForAPredecessorClosing(t *testing.T) {
	dir := short(t)
	state, sock := filepath.Join(dir, "state"), ipc.ScratchAddr(dir, "s.sock")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := store.Open(context.Background(), filepath.Join(state, "autodoc.db"))
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		time.Sleep(600 * time.Millisecond)
		_ = held.Close()
		close(released)
	}()
	start(t, writeConfig(t, sock, state, ""), sock)
	select {
	case <-released:
	default:
		t.Fatal("the daemon answered while its predecessor still held the store")
	}
}

// TestServeGivesUpOnAStoreStillHeld: a lease held past predecessorWait, with no lease-info, is
// ErrBusy as before; the wait is bounded.
func TestServeGivesUpOnAStoreStillHeld(t *testing.T) {
	old := predecessorWait
	predecessorWait = 300 * time.Millisecond
	t.Cleanup(func() { predecessorWait = old })
	dir := short(t)
	state, sock := filepath.Join(dir, "state"), ipc.ScratchAddr(dir, "s.sock")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := store.Open(context.Background(), filepath.Join(state, "autodoc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	began := time.Now()
	err = runServe(context.Background(), writeConfig(t, sock, state, ""), io.Discard, testBuild, nil, "")
	if !errors.Is(err, store.ErrBusy) {
		t.Fatalf("a store held throughout: %v, want store.ErrBusy", err)
	}
	if took := time.Since(began); took < predecessorWait || took > predecessorWait+5*time.Second {
		t.Errorf("gave up after %v, want about %v", took, predecessorWait)
	}
}

// TestACallsEventsAreTheCLIs: --call says hello as autodoc-cli, not as the TUI, so what it changes is
// attributed to it in sys.events, with who ran it: its pid and cwd, and its agent when it has one
// (docs/decisions/todos.md#a-cli-call-says-who-runs-it).
func TestACallsEventsAreTheCLIs(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "a.sock")
	cfg := writeConfig(t, sock, filepath.Join(dir, "state"), "")
	start(t, cfg, sock)
	var out bytes.Buffer
	if err := runCall(context.Background(), cfg, "preference.set", `["theme", "dark"]`, &out); err != nil {
		t.Fatal(err)
	}
	events := call(t, dial(t, sock), "sys.events", int64(0), int64(50)).(map[string]any)["events"].([]any)
	for _, e := range events {
		if e := e.(map[string]any); e["kind"] == "preference.changed" {
			wd, _ := os.Getwd()
			if c, _ := e["client"].(string); !strings.HasPrefix(c, rpc.CLIName+"(") || !strings.Contains(c, fmt.Sprintf("pid=%d cwd=%s)#", os.Getpid(), wd)) {
				t.Fatalf("preference.changed attributed to %q, want %s(pid=%d cwd=%s)#…", c, rpc.CLIName, os.Getpid(), wd)
			}
			return
		}
	}
	t.Fatalf("no preference.changed in sys.events: %v", events)
}

// TestServeAsAModeSaysWhyItServesNothing: --serve over a store its daemon already serves says so
// and exits 0, as the process the client started; a config it cannot read, or a data directory it
// cannot make, stops it before anything is bound, with exit 1.
func TestServeAsAModeSaysWhyItServesNothing(t *testing.T) {
	dir := short(t)
	sock := ipc.ScratchAddr(dir, "a.sock")
	cfg := writeConfig(t, sock, filepath.Join(dir, "state"), "")
	start(t, cfg, sock)
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"--serve", "--config", cfg}, testOptions, &stdout, &stderr); code != 0 ||
		!strings.Contains(stderr.String(), "autodoc is already serving") {
		t.Errorf("--serve beside its store's daemon: exit %d, %q", code, stderr.String())
	}
	bad := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(bad, []byte("not = [toml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runServe(context.Background(), bad, io.Discard, testBuild, nil, ""); err == nil || !strings.Contains(err.Error(), "config: invalid") {
		t.Errorf("--serve over an invalid config: %v", err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	under := filepath.Join(dir, "under.toml")
	conf := fmt.Sprintf("[server]\nsocket = %q\nstate_dir = %q\ndata_dir = %q\n", ipc.ScratchAddr(dir, "b.sock"), filepath.Join(dir, "state2"), filepath.Join(file, "data"))
	if err := os.WriteFile(under, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runServe(context.Background(), under, io.Discard, testBuild, nil, ""); err == nil || !strings.Contains(err.Error(), filepath.Join(file, "data")) {
		t.Errorf("--serve with a data directory under a file: %v", err)
	}
	if _, err := os.Stat(ipc.ScratchAddr(dir, "b.sock")); err == nil {
		t.Error("the socket was bound before the data directory was refused")
	}
	// the socket held by a daemon of another store, and by something that is no autodoc
	other := writeConfig(t, sock, filepath.Join(dir, "state3"), "")
	if err := runServe(context.Background(), other, io.Discard, testBuild, nil, ""); err == nil || !strings.Contains(err.Error(), "that is not serving") {
		t.Errorf("--serve on another store's daemon's socket: %v", err)
	}
	plain := ipc.ScratchAddr(dir, "p.sock")
	ln, err := ipc.Listen(plain, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	squatted := writeConfig(t, plain, filepath.Join(dir, "state4"), "")
	if err := runServe(context.Background(), squatted, io.Discard, testBuild, nil, ""); err == nil || !strings.Contains(err.Error(), "not an autodoc") {
		t.Errorf("--serve on a socket something else holds: %v", err)
	}
}
