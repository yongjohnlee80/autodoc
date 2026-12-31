package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/golib/logger"

	"github.com/yongjohnlee80/autodoc/core/config"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/internal/userdirs"
)

func load(t *testing.T, body string) (*config.Config, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return config.Load(p)
}

func TestLoadFillsDefaults(t *testing.T) {
	c, err := load(t, "[server]\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.Follow.PollInterval.Duration != config.DefaultPollInterval {
		t.Errorf("poll interval = %v", c.Follow.PollInterval.Duration)
	}
	if c.EmbeddingQueue.MaxInflight != 1 {
		t.Errorf("embedding concurrency = %d, want 1", c.EmbeddingQueue.MaxInflight)
	}
	if c.Log.Severity() != "" {
		t.Errorf("log level = %q, want none: every record logged", c.Log.Severity())
	}
	if c.Mail.KeepHandled.Duration != config.DefaultKeepHandled || config.DefaultKeepHandled != 720*time.Hour {
		t.Errorf("mail.keep_handled = %v, want 720h (30 days)", c.Mail.KeepHandled.Duration)
	}
}

func TestLoadReadsEverySetting(t *testing.T) {
	c, err := load(t, `
[server]
socket = "/tmp/a.sock"
state_dir = "/tmp/autodoc-state"
data_dir = "/tmp/autodoc-data"
[follow]
poll_interval = "500ms"
[embedding_queue]
max_inflight = 2
[log]
level = "Notice"
[mail]
keep_handled = "48h"
`)
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.Socket != "/tmp/a.sock" || c.Server.StateDir != "/tmp/autodoc-state" || c.Server.DataDir != "/tmp/autodoc-data" ||
		c.Follow.PollInterval.Duration != 500*time.Millisecond || c.EmbeddingQueue.MaxInflight != 2 {
		t.Errorf("server/follow = %+v %+v", c.Server, c.Follow)
	}
	if c.Log.Severity() != logger.SeverityNotice {
		t.Errorf("log level = %q, want Notice (any case)", c.Log.Severity())
	}
	if c.Mail.KeepHandled.Duration != 48*time.Hour {
		t.Errorf("mail.keep_handled = %v, want 48h", c.Mail.KeepHandled.Duration)
	}
}

func TestLoadRejects(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"unknown key", "[server]\nsockets = \"/y\"\n", "unknown settings"},
		{"a [[workspace]] section", "[[workspace]]\nname = \"kb\"\nroot = \"/x\"\n", "kept in the store"},
		{"bad duration", "[follow]\npoll_interval = \"soon\"\n", "invalid"},
		{"a negative poll", "[follow]\npoll_interval = \"-1s\"\n", "must be positive"},
		{"too many embedding calls", "[embedding_queue]\nmax_inflight = 3\n", "must be 1 or 2"},
		{"not TOML", "[[server\n", "invalid"},
		{"an unknown log level", "[log]\nlevel = \"loud\"\n", `log.level "loud": want debug, info, notice, warning, error or critical`},
		{"an [embedding] section", "[embedding]\nprovider = \"ollama\"\nmodel = \"m\"\n", "kept in the store"},
		{"handled mail kept under a day", "[mail]\nkeep_handled = \"12h\"\n", "mail.keep_handled must be at least 24h"},
		{"an unknown store engine", "[store]\nengine = \"oracle\"\n", `store.engine must be "sqlite" or "postgres"`},
		{"a PostgreSQL store with no DSN variable", "[store]\nengine = \"postgres\"\nschema = \"autodoc\"\n", "store.dsn_env must name"},
		{"a PostgreSQL store's schema not plain", "[store]\nengine = \"postgres\"\ndsn_env = \"D\"\nschema = \"Auto-Doc\"\n", "store.schema must be a plain name"},
		{"a PostgreSQL store's schema in pg_", "[store]\nengine = \"postgres\"\ndsn_env = \"D\"\nschema = \"pg_x\"\n", "store.schema must be a plain name"},
		{"a SQLite store with PostgreSQL's settings", "[store]\ndsn_env = \"D\"\n", "are a PostgreSQL store's"},
	} {
		_, err := load(t, c.body)
		if !errors.Is(err, config.ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want ErrInvalid mentioning %q", c.name, err, c.want)
		}
	}
}

// socketIn is the daemon's address when its runtime directory is dir: the socket in it on Unix; on
// Windows the user's named pipe, which no folder holds.
func socketIn(dir string) string {
	if runtime.GOOS == "windows" {
		return ipc.DefaultAddr(dir)
	}
	return filepath.Join(dir, "autodoc.sock")
}

func TestPaths(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if p, _ := config.DefaultPath(); p != filepath.Join(cfg, "autodoc", "config.toml") {
		t.Errorf("DefaultPath = %q", p)
	}
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	if d, err := (config.Server{}).StateDirPath(); err != nil || d != filepath.Join(state, "autodoc") {
		t.Errorf("StateDirPath = %q, %v", d, err)
	} else if _, err := os.Stat(d); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("resolving the state directory touched the disk: %v", err)
	}
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	if p, err := (config.Server{}).StorePath(); err != nil || p != filepath.Join(data, "autodoc", "autodoc.db") {
		t.Errorf("StorePath = %q, %v", p, err)
	} else if _, err := os.Stat(filepath.Dir(p)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("resolving the store touched the disk: %v", err)
	}
	run := filepath.FromSlash("/run/user/1000")
	t.Setenv("XDG_RUNTIME_DIR", run)
	if s, _ := (config.Server{}).SocketPath(); s != socketIn(run) {
		t.Errorf("SocketPath = %q", s)
	}
	if _, err := (config.Server{Socket: "/" + strings.Repeat("x", 120)}).SocketPath(); !errors.Is(err, config.ErrInvalid) {
		t.Errorf("an over-long socket path: %v, want ErrInvalid before bind", err)
	}
}

// TestPathsFallBackToTheHome: with no XDG variable, each path is under the home directory, as
// the XDG spec's defaults; a configured directory's "~/" is the home too.
func TestPathsFallBackToTheHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv(userdirs.HomeVariable, home)
	for _, v := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(v, "")
	}
	if p, err := config.DefaultPath(); err != nil || p != filepath.Join(home, ".config", "autodoc", "config.toml") {
		t.Errorf("DefaultPath = %q, %v", p, err)
	}
	state := filepath.Join(home, ".local", "state", "autodoc")
	if d, err := (config.Server{}).StateDirPath(); err != nil || d != state {
		t.Errorf("StateDirPath = %q, %v", d, err)
	}
	if p, err := (config.Server{}).StorePath(); err != nil || p != filepath.Join(home, ".local", "share", "autodoc", "autodoc.db") {
		t.Errorf("StorePath = %q, %v", p, err)
	}
	if p, err := (config.Server{DataDir: "~/data"}).StorePath(); err != nil || p != filepath.Join(home, "data", "autodoc.db") {
		t.Errorf("StorePath under a configured ~/data = %q, %v", p, err)
	}
	// no runtime directory: the socket goes in the state directory (on Linux; Darwin's is $TMPDIR,
	// Windows' the user's pipe)
	if runtime.GOOS != "darwin" {
		if s, err := (config.Server{}).SocketPath(); err != nil || s != socketIn(state) {
			t.Errorf("SocketPath = %q, %v", s, err)
		}
	}
}

// TestSessionsAreOnByDefaultButOnMacOS: unset is on, except on macOS; set is what it says, on each.
func TestSessionsAreOnByDefaultButOnMacOS(t *testing.T) {
	yes, no := true, false
	for goos, unset := range map[string]bool{"linux": true, "windows": true, "darwin": false} {
		for _, c := range []struct {
			enabled *bool
			want    bool
		}{{nil, unset}, {&yes, true}, {&no, false}} {
			if got := (config.Sessions{Enabled: c.enabled}).OnFor(goos); got != c.want {
				t.Errorf("on %s, set %v: %v, want %v", goos, c.enabled != nil, got, c.want)
			}
		}
	}
	if s := (config.Sessions{}); s.On() != s.OnFor(runtime.GOOS) {
		t.Error("On is not this system's default")
	}
}

// TestMissingFileIsDefaults: no file is every default, as AutoDB's; an unreadable
// one is an error, but not an invalid configuration.
func TestMissingFileIsDefaults(t *testing.T) {
	c, err := config.Load(filepath.Join(t.TempDir(), "none.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Follow.PollInterval.Duration != config.DefaultPollInterval {
		t.Errorf("defaults %+v", c)
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode-000 file")
	}
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps no read permission in a file's mode: a mode-000 file is only read-only")
	}
	p := filepath.Join(t.TempDir(), "locked.toml")
	if err := os.WriteFile(p, []byte("[follow]\n"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(p); err == nil || errors.Is(err, config.ErrInvalid) {
		t.Errorf("an unreadable file: %v", err)
	}
}
