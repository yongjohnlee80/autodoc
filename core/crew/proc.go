package crew

import (
	"os"
	"slices"
	"strconv"
	"strings"
)

// A host's process reference is "<boot id>:<pid ns>:<pid>:<start time>"
// (docs/decisions/crew.md#scopes-and-fenced-ownership): what tells a dead holder from a live one,
// and a reused pid from its first owner. ProcRef makes it for a process; procDead reads it back.

// procRef is a parsed process reference.
type procRef struct {
	boot  string
	ns    string
	pid   int
	start string
}

// parseProc splits a process reference; ok is false for "" or a malformed one.
func parseProc(s string) (procRef, bool) {
	parts := strings.Split(s, ":")
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[3] == "" {
		return procRef{}, false
	}
	pid, err := strconv.Atoi(parts[2])
	if err != nil || pid <= 0 {
		return procRef{}, false
	}
	return procRef{boot: parts[0], ns: parts[1], pid: pid, start: parts[3]}, true
}

// String is the reference as stored.
func (p procRef) String() string {
	return p.boot + ":" + p.ns + ":" + strconv.Itoa(p.pid) + ":" + p.start
}

// procDead reports whether the process a reference names is KNOWN to be gone: another boot, no
// such pid, or a pid now held by a later process (another start time), all read in the daemon's own
// pid namespace. "" or a malformed reference, another namespace, or any read error is unknown,
// which is not dead: then the holder's lease decides, never a guess.
func procDead(s string) bool {
	p, ok := parseProc(s)
	if !ok {
		return false
	}
	return procs.dead(p)
}

// ProcMade says when the process pid was made, in whatever count tells it from a later one with that pid, and
// whether nobody has the pid or its process has ended. The program sets it before anything here runs, for a
// system that this package can't read itself (proc_other.go); on Linux and macOS it is not asked.
var ProcMade func(pid int) (at string, gone bool, err error)

// ProcParent and ProcCommand say, where ProcMade does and set as it is, what started the process pid (0 for
// none) with the name of pid's own program, and pid's command line in words.
var (
	ProcParent  func(pid int) (parent int, name string, err error)
	ProcCommand func(pid int) ([]string, error)
)

// procReader reads the running system; tests replace procs.
type procReader interface {
	dead(p procRef) bool
	ref(pid int) (procRef, error)
}

// ProcRef is the reference for process pid, as a host sends it with crew.claim.
func ProcRef(pid int) (string, error) {
	p, err := procs.ref(pid)
	if err != nil {
		return "", err
	}
	return p.String(), nil
}

// ProcGone reports whether the process ref names is known to be gone (procDead): another boot, no
// such pid, or the pid held by a later process. "" or an unreadable reference is not gone.
func ProcGone(ref string) bool { return procDead(ref) }

// AncestorNamed is the nearest ancestor of this process whose command is name (its comm, or its
// argv[0]'s base name), and false when none is, or the platform can't tell: an agy agent's bridge
// finds the agy it runs under, to end with it.
func AncestorNamed(name string) (int, bool) { return ancestorNamed(name) }

// UnderSharedOpenCode reports whether the nearest OpenCode this process runs under is the user's
// shared background server (sharedOpenCode), a shell or another program between them passed over.
// That server has the environment of whoever started it, so the crew context a process finds there
// may be another's. An error is "can't tell", which is neither: what runs above couldn't be read.
func UnderSharedOpenCode() (bool, error) {
	argv, err := nearestCommand("opencode")
	return err == nil && sharedOpenCode(argv), err
}

// nearestCommand is the command line of this process's nearest ancestor named name (its command's
// name, or its argv[0]'s, without Windows's .exe), nil when none is. It fails where an ancestor, or
// that one's command line, can't be read.
func nearestCommand(name string) ([]string, error) {
	return nearestCommandOf(os.Getpid(), name, procParent, procArgv)
}

// nearestCommandOf is nearestCommand for process self, its parents and command lines read by parentOf
// and argvOf (procParent and procArgv; a cell gives its own).
func nearestCommandOf(self int, name string, parentOf func(int) (int, string, error), argvOf func(int) ([]string, error)) ([]string, error) {
	pid, _, err := parentOf(self)
	for seen := 0; err == nil && pid > 1 && seen < 64; seen++ {
		argv, argvErr := argvOf(pid)
		var parent int
		var comm string
		parent, comm, err = parentOf(pid)
		// the name before the error: what can't be read above this one says nothing of it
		if programName(comm) == name || argvErr == nil && len(argv) > 0 && programName(argv[0]) == name {
			return argv, argvErr
		}
		pid = parent // one of another user's may keep its command line to itself: its name is enough
	}
	return nil, err
}

// programName is the name of the program at path: its last element, without Windows's .exe.
func programName(path string) string {
	base := path[strings.LastIndexAny(path, `/\`)+1:]
	if n := len(base) - len(".exe"); n > 0 && strings.EqualFold(base[n:], ".exe") {
		return strings.ToLower(base[:n])
	}
	return base
}

// sharedOpenCode is whether argv is OpenCode 2's shared background server: `opencode serve
// --service` (2.5.1). An agent's private one is `opencode serve --stdio --port 0`.
func sharedOpenCode(argv []string) bool {
	return slices.Contains(argv, "serve") && slices.Contains(argv, "--service")
}
