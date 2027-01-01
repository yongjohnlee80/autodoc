//go:build !linux && !darwin

package crew

import "errors"

// Elsewhere there is no /proc to read, and the program says when a process was made (ProcMade), as AutoDoc does
// on Windows. A reference is "made:made:<pid>:<time>": no two processes have one pid and one time, in whatever
// boot, so the boot's part and the namespace's are constants. Where nothing tells the time, no process has a
// reference: every holder's state is unknown, and its lease decides.
var procs procReader = otherProcs{}

// madeNS stands in for the boot id and the pid namespace.
const madeNS = "made"

type otherProcs struct{}

func (otherProcs) made(pid int) (at string, gone bool, err error) {
	if ProcMade == nil {
		return "", false, errors.New("crew: process references need /proc")
	}
	return ProcMade(pid)
}

func (o otherProcs) ref(pid int) (procRef, error) {
	at, _, err := o.made(pid)
	if err != nil {
		return procRef{}, err
	}
	return procRef{boot: madeNS, ns: madeNS, pid: pid, start: at}, nil
}

func (o otherProcs) dead(p procRef) bool {
	if p.boot != madeNS || p.ns != madeNS {
		return false // not a reference this system made
	}
	at, gone, err := o.made(p.pid)
	return gone || err == nil && at != p.start // the pid is a later process's now
}

// ancestorNamed can't tell without /proc.
func ancestorNamed(string) (int, bool) { return 0, false }

// procArgv can't tell without /proc.
func procArgv(int) ([]string, error) {
	return nil, errors.New("crew: command lines need /proc")
}
