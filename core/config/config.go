package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/yongjohnlee80/autodoc/core/paths"
	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/golib/errs"
	"github.com/yongjohnlee80/golib/logger"
)

// ErrInvalid is a configuration that cannot be used; the message says which setting and why.
var ErrInvalid = errs.Sentinel(errs.ErrInvalidArgument, "config: invalid")

// Config is the whole file, with defaults filled in.
type Config struct {
	Server         Server         `toml:"server"`
	Follow         Follow         `toml:"follow"`
	EmbeddingQueue EmbeddingQueue `toml:"embedding_queue"`
	Log            Log            `toml:"log"`
	Mail           Mail           `toml:"mail"`
	Sessions       Sessions       `toml:"sessions"`
	Store          Store          `toml:"store"`
}

// Store configures where the daemon's store is (docs/decisions/store.md#the-daemon-on-postgresql):
// a SQLite file, the default (autodoc.db in server.data_dir), or a PostgreSQL database.
type Store struct {
	// Engine is "sqlite" (the default, "" too) or "postgres".
	Engine string `toml:"engine"`
	// DSNEnv names the environment variable a PostgreSQL store's DSN is read from: the DSN itself,
	// which holds a password, is never written in the file.
	DSNEnv string `toml:"dsn_env"`
	// Schema is the schema a PostgreSQL store's tables live in, made when missing.
	Schema string `toml:"schema"`
	// KeyFile is a PostgreSQL store's key, which seals its secrets; "" is store.key in the data
	// directory, where a SQLite store's file would be.
	KeyFile string `toml:"key_file"`
}

// StoreKeyName is a PostgreSQL store's key file's name in the data directory, when store.key_file
// is not set.
const StoreKeyName = "store.key"

// Postgres reports whether the store is on PostgreSQL.
func (s Store) Postgres() bool { return s.Engine == "postgres" }

// Mail configures crew mail's retention (docs/decisions/crew.md#handled-mail-is-kept-for-a-window).
type Mail struct {
	// KeepHandled is how long handled mail is kept before the daemon deletes it: 720h (30 days) when
	// unset, at least 24h. Unread reports and open requests are kept however old.
	KeepHandled Duration `toml:"keep_handled"`
}

// DefaultKeepHandled and MinKeepHandled are mail.keep_handled's default and its least (core/mail's
// own, which the daemon's sweep holds to as well).
const (
	DefaultKeepHandled = 30 * 24 * time.Hour
	MinKeepHandled     = 24 * time.Hour
)

// Sessions configures work sessions (docs/decisions/sessions.md).
type Sessions struct {
	// Enabled is whether a window's agents and terminals live in a session, and can go on without it:
	// when unset, true but on macOS (OnFor). false ends them with their window, unless --new or
	// --session asks for one.
	Enabled *bool `toml:"enabled"`
	// KeepEvents is how long what happened in a session is kept once the session is over: 2160h (90
	// days) when unset, at least 24h. The sessions themselves are kept for good.
	KeepEvents Duration `toml:"keep_events"`
}

// On is Enabled, or its default on this system.
func (s Sessions) On() bool { return s.OnFor(runtime.GOOS) }

// OnFor is On for the system goos names: off by default on macOS, where nobody has tried sessions by
// hand yet, and on elsewhere.
func (s Sessions) OnFor(goos string) bool {
	if s.Enabled != nil {
		return *s.Enabled
	}
	return goos != "darwin"
}

// DefaultKeepEvents and MinKeepEvents are sessions.keep_events' default and its least.
const (
	DefaultKeepEvents = 90 * 24 * time.Hour
	MinKeepEvents     = 24 * time.Hour
)

// Log configures the daemon's log.
type Log struct {
	// Level is the least severe record the daemon logs: debug, info, notice, warning, error or
	// critical, in any case. "" logs every record. normalize checks it; Severity reads it.
	Level string `toml:"level"`
}

// ParseLogLevel is v as the logger's severity, any case. Any other name is an error that quotes v and
// lists the six names, which every log-level setting refuses with (the config's, the server's,
// --log-level), each behind its own prefix.
func ParseLogLevel(v string) (logger.Severity, error) {
	s, err := logger.ParseSeverity(v)
	if err != nil {
		return "", fmt.Errorf("%q: want debug, info, notice, warning, error or critical", v)
	}
	return s, nil
}

// Severity is the level as the logger's severity, "" when none is set.
func (l Log) Severity() logger.Severity {
	s, _ := logger.ParseSeverity(l.Level)
	return s
}

// EmbeddingQueue bounds concurrent provider calls across every workspace.
type EmbeddingQueue struct {
	MaxInflight int `toml:"max_inflight"`
}

// Server is where the daemon listens and keeps its state.
type Server struct {
	Socket   string `toml:"socket"`    // the unix socket; "" resolves to the default
	StateDir string `toml:"state_dir"` // the state directory; "" resolves to the default
	DataDir  string `toml:"data_dir"`  // the store's directory; "" resolves to the default
}

// Follow configures how workspaces follow their roots.
type Follow struct {
	PollInterval Duration `toml:"poll_interval"`
}

// Duration is a time.Duration written as a string ("2s", "500ms").
type Duration struct{ time.Duration }

// UnmarshalText reads a duration string.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

// DefaultPollInterval is the watch fallback's listing interval when none is configured.
const DefaultPollInterval = 2 * time.Second

// DefaultPath is where the configuration file lives: $XDG_CONFIG_HOME/autodoc/config.toml, else
// ~/.config/autodoc/config.toml.
func DefaultPath() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%w: no XDG_CONFIG_HOME and no home directory", ErrInvalid)
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "autodoc", "config.toml"), nil
}

// Load reads and validates the configuration file at file. A missing file is not an error: every
// value is a default (and there is no workspace until one is configured), as AutoDB's is. A file
// that cannot be read is the machine's problem, not the configuration's; one that does not parse,
// or names an unknown setting, is invalid, so a misspelled setting is reported instead of ignored.
func Load(file string) (*Config, error) {
	var c Config
	md, err := toml.DecodeFile(file, &c)
	var pe *fs.PathError
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c = Config{}
		if err := c.normalize(); err != nil {
			return nil, err
		}
		return &c, nil
	case errors.As(err, &pe):
		return nil, fmt.Errorf("config: %s: %w", file, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, file, err)
	}
	if extra := md.Undecoded(); len(extra) > 0 {
		keys := make([]string, len(extra))
		for i, k := range extra {
			keys[i] = k.String()
			if keys[i] == "embedding" || strings.HasPrefix(keys[i], "embedding.") {
				return nil, fmt.Errorf("%w: %s: [embedding]: embedding providers are kept in the store now, their keys sealed; add them in the TUI's Preferences (autodoc --ui, then SPC ,), and remove the section", ErrInvalid, file)
			}
			if keys[i] == "workspace" || strings.HasPrefix(keys[i], "workspace.") {
				return nil, fmt.Errorf("%w: %s: [[workspace]]: workspaces are kept in the store now; add them in the TUI's workspace manager (autodoc --ui, then w) or with workspace.add, and remove the section", ErrInvalid, file)
			}
		}
		return nil, fmt.Errorf("%w: %s: unknown settings %s", ErrInvalid, file, strings.Join(keys, ", "))
	}
	if err := c.normalize(); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &c, nil
}

// normalize fills defaults, expands roots, and checks what can be checked without the filesystem.
func (c *Config) normalize() error {
	if c.EmbeddingQueue.MaxInflight == 0 {
		c.EmbeddingQueue.MaxInflight = 1
	}
	if c.EmbeddingQueue.MaxInflight < 1 || c.EmbeddingQueue.MaxInflight > 2 {
		return fmt.Errorf("%w: embedding_queue.max_inflight must be 1 or 2", ErrInvalid)
	}
	if c.Follow.PollInterval.Duration == 0 {
		c.Follow.PollInterval.Duration = DefaultPollInterval
	}
	if c.Follow.PollInterval.Duration < 0 {
		return fmt.Errorf("%w: follow.poll_interval must be positive", ErrInvalid)
	}
	if c.Mail.KeepHandled.Duration == 0 {
		c.Mail.KeepHandled.Duration = DefaultKeepHandled
	}
	if c.Mail.KeepHandled.Duration < MinKeepHandled {
		return fmt.Errorf("%w: mail.keep_handled must be at least 24h (it is %s)", ErrInvalid, c.Mail.KeepHandled.Duration)
	}
	if c.Sessions.KeepEvents.Duration == 0 {
		c.Sessions.KeepEvents.Duration = DefaultKeepEvents
	}
	if c.Sessions.KeepEvents.Duration < MinKeepEvents {
		return fmt.Errorf("%w: sessions.keep_events must be at least 24h (it is %s)", ErrInvalid, c.Sessions.KeepEvents.Duration)
	}
	if c.Log.Level != "" {
		if _, err := ParseLogLevel(c.Log.Level); err != nil {
			return fmt.Errorf("%w: log.level %w", ErrInvalid, err)
		}
	}
	return c.Store.check()
}

// storeSchema is a schema name a PostgreSQL store may have: a plain identifier, not pg_.
var storeSchema = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// check refuses a [store] the daemon could not open, naming the field.
func (s *Store) check() error {
	switch s.Engine {
	case "", "sqlite":
		if s.DSNEnv != "" || s.Schema != "" || s.KeyFile != "" {
			return fmt.Errorf("%w: store.dsn_env, store.schema and store.key_file are a PostgreSQL store's: set store.engine = \"postgres\", or remove them", ErrInvalid)
		}
		return nil
	case "postgres":
	default:
		return fmt.Errorf("%w: store.engine must be \"sqlite\" or \"postgres\" (it is %q)", ErrInvalid, s.Engine)
	}
	switch {
	case s.DSNEnv == "":
		return fmt.Errorf("%w: store.dsn_env must name the environment variable holding the PostgreSQL store's DSN", ErrInvalid)
	case !storeSchema.MatchString(s.Schema) || strings.HasPrefix(s.Schema, "pg_"):
		return fmt.Errorf("%w: store.schema must be a plain name (lowercase letters, digits and _, not starting with a digit or pg_), it is %q", ErrInvalid, s.Schema)
	case !postgresStoreBuild:
		return fmt.Errorf("%w: store.engine = \"postgres\" needs the server build (-tags server): this build has no PostgreSQL store", ErrInvalid)
	}
	return nil
}

// maxSocketPath bounds a unix socket path below the kernels' sockaddr_un limits (104 bytes on
// Darwin, 108 on Linux), so a long path fails here with its length rather than at bind with EINVAL.
const maxSocketPath = 100

// SocketPath resolves the unix socket the daemon listens on and clients dial.
func (s Server) SocketPath() (string, error) {
	p := s.Socket
	if p == "" {
		dir, err := runtimeDir()
		if err != nil {
			return "", err
		}
		p = ipc.DefaultAddr(dir)
	}
	if len(p) > maxSocketPath {
		return "", fmt.Errorf("%w: socket path %q is %d bytes, over the %d-byte limit — set server.socket to something shorter", ErrInvalid, p, len(p), maxSocketPath)
	}
	return p, nil
}

// RuntimeDir is where a per-user socket goes (runtimeDir): the daemon's, and a profiling
// monitor's when none is named.
func RuntimeDir() (string, error) { return runtimeDir() }

// MaxSocketPath is maxSocketPath, for a socket other than the daemon's (a profiling monitor's).
const MaxSocketPath = maxSocketPath

// runtimeDir is where the socket goes: $XDG_RUNTIME_DIR, then the per-user $TMPDIR on Darwin, then
// the state directory.
func runtimeDir() (string, error) {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d, nil
	}
	if runtime.GOOS == "darwin" {
		if d := os.TempDir(); d != "" {
			return d, nil
		}
	}
	return Server{}.StateDirPath()
}

// StateDirPath resolves the state directory: server.state_dir, else $XDG_STATE_HOME/autodoc, else
// ~/.local/state/autodoc. The daemon's log lives here. It creates nothing: a mode that writes there
// makes it (internal/endpoint).
func (s Server) StateDirPath() (string, error) {
	return xdgDir(s.StateDir, "XDG_STATE_HOME", filepath.Join(".local", "state"))
}

// StoreName is the store's file name in the data directory.
const StoreName = "autodoc.db"

// StorePath resolves the store: server.data_dir, else $XDG_DATA_HOME/autodoc, else
// ~/.local/share/autodoc, and autodoc.db in it. It creates nothing: a mode that opens the store
// makes its directory (internal/endpoint). The store holds the
// workspaces, which nothing rebuilds, so it is data rather than state; it is never in a root.
func (s Server) StorePath() (string, error) {
	dir, err := xdgDir(s.DataDir, "XDG_DATA_HOME", filepath.Join(".local", "share"))
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, StoreName), nil
}

// xdgDir is a configured directory, else $env/autodoc, else ~/fallback/autodoc.
func xdgDir(configured, env, fallback string) (string, error) {
	dir := configured
	if dir == "" {
		base := os.Getenv(env)
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("%w: no %s and no home directory", ErrInvalid, env)
			}
			base = filepath.Join(home, fallback)
		}
		dir = filepath.Join(base, "autodoc")
	} else {
		var err error
		if dir, err = paths.ExpandHome(dir); err != nil {
			return "", fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	return dir, nil
}
