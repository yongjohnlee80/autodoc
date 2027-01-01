package sessionhost

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yongjohnlee80/autodoc/internal/ipc"
	"github.com/yongjohnlee80/autodoc/internal/proctree"
)

// readyLine is what a host prints once a window can attach.
const readyLine = "ready"

// startWait is how long a host may take to say so.
const startWait = 15 * time.Second

// Folder is where the hosts of a state folder have their sockets and logs, and work.
func Folder(stateDir string) string { return filepath.Join(stateDir, "session") }

func address(stateDir, id string) string { return ipc.AddrIn(Folder(stateDir), id+".sock") }

func logPath(stateDir, id string) string { return filepath.Join(Folder(stateDir), id+".log") }

// CheckID is why id can't be a session's: it is part of a file's name, a socket's and a systemd unit's.
func CheckID(id string) error {
	ok := func(r rune) bool { return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' }
	if id == "" || len(id) > 32 || strings.ContainsFunc(id, func(r rune) bool { return !ok(r) }) {
		return fmt.Errorf("%q is no session's id: up to 32 of a-z and 0-9", id)
	}
	return nil
}

// NewID is a session's id that no other has: an id is never used again, for what is kept of a session is
// kept by it.
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // it never fails (crypto/rand)
	return hex.EncodeToString(b)
}

// Run is a host's process: it listens at o.Session's address in stateDir, says on ready that it does,
// and serves until the session ends or ctx does.
func Run(ctx context.Context, stateDir string, o Options, ready io.WriteCloser) error {
	if err := CheckID(o.Session); err != nil {
		return err
	}
	stateDir, err := filepath.Abs(stateDir) // before the folder changes
	if err != nil {
		return err
	}
	dir := Folder(stateDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// a process holds the folder it works in: Windows lets nobody delete or rename it
	if err := os.Chdir(dir); err != nil {
		return err
	}
	ln, err := ipc.Listen(address(stateDir, o.Session), func(err error) { fmt.Fprintln(os.Stderr, "session host:", err) })
	if err != nil {
		return err
	}
	defer ln.Remove()
	if err := proctree.TakeCtrlC(); err != nil { // for the programs in its terminals: this process was started detached
		fmt.Fprintln(os.Stderr, "session host: Ctrl+C may not stop a program in a terminal:", err)
	}
	o.Journal = journalPath(stateDir, o.Session)
	h := New(o)
	defer h.openEditor(stateDir)()
	stop := context.AfterFunc(ctx, func() { h.end("the system stopped it") })
	defer stop()
	_, err = fmt.Fprintln(ready, readyLine)
	if err = errors.Join(err, ready.Close()); err != nil {
		_ = ln.Close()
		return fmt.Errorf("nobody waits for this host: %w", err)
	}
	err = h.Serve(ln)
	if s, serr := os.Stat(logPath(stateDir, o.Session)); serr == nil && s.Size() == 0 {
		_ = os.Remove(logPath(stateDir, o.Session)) // it had nothing to say
	}
	return err
}

// Launch is a host to start.
type Launch struct {
	Exe      string   // the autodoc that runs it
	Args     []string // its arguments, --session-host among them; a path in them is absolute
	StateDir string
	Session  string
	Product  string
	// Shared, when not nil, is told that the host has no memory group of its own, and why: it is in
	// this process's, or in that of whoever started it. The host's log says it too.
	Shared  func(why error)
	Environ []string // what the host's own few variables are taken from (CleanEnviron); nil is this process's
}

// ErrRuns is a start of a session that has its host already.
var ErrRuns = errors.New("the session's process runs already")

// Runs reports whether the process of the session of that id answers.
func Runs(ctx context.Context, stateDir, id string) bool {
	if CheckID(id) != nil {
		return false
	}
	c, err := ipc.Dial(ctx, address(stateDir, id))
	if err == nil {
		_ = c.Close()
	}
	return err == nil
}

// Start starts a host that outlives this process, and returns once a window can attach to it. Where
// systemd runs, the host is in a scope of its own, so that running out of memory here doesn't end it.
func Start(ctx context.Context, l Launch) error {
	if err := CheckID(l.Session); err != nil {
		return err
	}
	var err error
	if l.StateDir, err = filepath.Abs(l.StateDir); err != nil {
		return err
	}
	if err := os.MkdirAll(Folder(l.StateDir), 0o700); err != nil {
		return err
	}
	if c, err := ipc.Dial(ctx, address(l.StateDir, l.Session)); err == nil {
		_ = c.Close()
		return ErrRuns
	}
	argv := append([]string{l.Exe}, l.Args...)
	if apart := proctree.Apart(l.Product+"-session-"+l.Session, argv); apart != nil {
		err := l.start(ctx, apart)
		if err == nil || ctx.Err() != nil {
			return err
		}
		// no systemd answers for this user, as in a container, or it refuses: the host is as good, but
		// for its scope
		why := fmt.Errorf("it runs in the memory group it was started from: %w", err)
		if log, err := os.OpenFile(logPath(l.StateDir, l.Session), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, _ = fmt.Fprintln(log, why)
			_ = log.Close()
		}
		if l.Shared != nil {
			l.Shared(why)
		}
	}
	return l.start(ctx, argv)
}

func (l Launch) start(ctx context.Context, argv []string) error {
	log, err := os.OpenFile(logPath(l.StateDir, l.Session), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	var before int64 // what is in it from another time
	if s, err := log.Stat(); err == nil {
		before = s.Size()
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	environ := l.Environ
	if environ == nil {
		environ = os.Environ()
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = Folder(l.StateDir), CleanEnviron(environ)
	cmd.Stdout, cmd.Stderr = w, log
	err = proctree.StartDetached(cmd)
	_ = w.Close()
	if err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	said := make(chan bool, 1)
	go func() {
		line, _ := bufio.NewReader(r).ReadString('\n')
		said <- strings.TrimSpace(line) == readyLine
	}()
	ctx, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	select {
	case ok := <-said:
		if ok {
			return nil
		}
		_ = cmd.Process.Kill()
		err = <-ended
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		<-ended
		err = ctx.Err()
	}
	b, _ := os.ReadFile(logPath(l.StateDir, l.Session))
	if why := strings.TrimSpace(string(b[min(before, int64(len(b))):])); why != "" {
		return fmt.Errorf("the session's process did not start: %s", why)
	}
	return fmt.Errorf("the session's process did not start: %w", err)
}

// keptNames are the variables that a host needs for itself, with those that begin with keptPrefix.
var (
	keptNames = []string{
		"HOME", "USER", "LOGNAME", "PATH", "SHELL", "LANG", "TZ", "TMPDIR",
		"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "DBUS_SESSION_BUS_ADDRESS",
		"SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "COMSPEC", "PATHEXT", "TEMP", "TMP",
		"USERPROFILE", "USERNAME", "USERDOMAIN", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA", "PROGRAMDATA",
	}
	keptPrefix = "LC_"
)

// CleanEnviron is what a host has of environ: a few names, and no more. The window may have been
// started from an agent's shell, whose credentials the host would keep for days. A program's own
// environment comes with its plan.
func CleanEnviron(environ []string) []string {
	var out []string
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		name = strings.ToUpper(name)
		if slices.Contains(keptNames, name) || strings.HasPrefix(name, keptPrefix) {
			out = append(out, kv)
		}
	}
	return out
}

// endWait is how long End waits for a host to be over: its programs have two seconds, and it reports
// what happened.
const endWait = 20 * time.Second

// End ends the session of that id, with every program in it, and returns once its host is over. It
// needs no attachment, and speaks to a host of any protocol.
func End(ctx context.Context, stateDir, id string) error {
	if err := CheckID(id); err != nil {
		return err
	}
	c, err := ipc.Dial(ctx, address(stateDir, id))
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(endWait))
	if _, err := c.Write(frame{kind: kindEnd}.append(nil)); err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, c) // the host hangs up as it begins to end
	for end := time.Now().Add(endWait); time.Now().Before(end); {
		p, err := ipc.Dial(ctx, address(stateDir, id))
		if err != nil {
			return ctx.Err() // nobody listens there any more
		}
		_ = p.Close()
		select {
		// NOTE: can't announce: the host is over once nobody answers at its address
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return errors.New("its process does not end")
}

// Connect attaches to the host of a session in stateDir, as Attach does.
func Connect(ctx context.Context, stateDir, id, product string, takeover bool, letGo func(), more ...WindowOption) (*Window, error) {
	if err := CheckID(id); err != nil {
		return nil, err
	}
	c, err := ipc.Dial(ctx, address(stateDir, id))
	if err != nil {
		return nil, err
	}
	return Attach(c, product, takeover, letGo, more...)
}
