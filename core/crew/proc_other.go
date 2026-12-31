//go:build !linux && !darwin

package crew

import "github.com/yongjohnlee80/autodoc/internal/proctree"

// Elsewhere there is no /proc to read, and the system is asked when a process was made (proctree.Made), which
// Windows tells. A reference is "windows:windows:<pid>:<made>": no two processes have one pid and one time, in
// whatever boot, so the boot's part and the namespace's are constants. Where nothing tells it, no process has
// a reference: every holder's state is unknown, and its lease decides.
var procs procReader = otherProcs{}

// otherNS stands in for the boot id and the pid namespace.
const otherNS = "windows"

type otherProcs struct{}

func (otherProcs) ref(pid int) (procRef, error) {
	at, _, err := proctree.Made(pid)
	if err != nil {
		return procRef{}, err
	}
	return procRef{boot: otherNS, ns: otherNS, pid: pid, start: at}, nil
}

func (otherProcs) dead(p procRef) bool {
	if p.boot != otherNS || p.ns != otherNS {
		return false // not a reference this system made
	}
	at, gone, err := proctree.Made(p.pid)
	return gone || err == nil && at != p.start // the pid is a later process's now
}

// ancestorNamed can't tell without /proc.
func ancestorNamed(string) (int, bool) { return 0, false }
