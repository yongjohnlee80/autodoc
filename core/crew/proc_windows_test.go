package crew

import (
	"errors"
	"testing"
)

// TestAReferenceByTheTimeAProcessWasMade: where this package can't read the system, the program says when a
// process was made (ProcMade). The reference holds that. The process is gone when the program says so, or
// when the pid is one of another time. An error, another system's reference, and a program that says nothing
// are no word on it.
func TestAReferenceByTheTimeAProcessWasMade(t *testing.T) {
	was := ProcMade
	defer func() { ProcMade = was }()
	says := func(at string, gone bool, err error) {
		ProcMade = func(pid int) (string, bool, error) {
			if pid != 42 {
				t.Errorf("asked for %d", pid)
			}
			return at, gone, err
		}
	}
	says("1000", false, nil)
	ref, err := ProcRef(42)
	if p, ok := parseProc(ref); err != nil || !ok || p.pid != 42 || p.start != "1000" || p.String() != ref {
		t.Fatalf("the reference is %q, %v", ref, err)
	}
	refused := errors.New("refused")
	for what, c := range map[string]struct {
		at   string
		gone bool
		err  error
		want bool
	}{
		"as it was":     {"1000", false, nil, false},
		"another time":  {"2000", false, nil, true},
		"nobody's":      {"", true, refused, true},
		"can't be told": {"", false, refused, false},
	} {
		if says(c.at, c.gone, c.err); ProcGone(ref) != c.want {
			t.Errorf("%s: gone is %v", what, !c.want)
		}
	}
	says("", true, refused)
	if _, err := ProcRef(42); !errors.Is(err, refused) {
		t.Errorf("a reference for one that is gone: %v", err)
	}
	if ProcGone("4f1c0f6e:4026531836:42:1000") {
		t.Error("another system's reference reads as gone")
	}
	ProcMade = nil
	if _, err := ProcRef(42); err == nil || ProcGone(ref) {
		t.Errorf("a program that says nothing: %v, gone %v", err, ProcGone(ref))
	}
}
