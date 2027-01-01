package crew

import "testing"

// TestSharedOpenCodeIsToldByItsCommandLine, with the command lines OpenCode 2.5.1 runs under.
func TestSharedOpenCodeIsToldByItsCommandLine(t *testing.T) {
	const bin = "/usr/lib/opencode/opencode"
	for _, c := range []struct {
		argv   []string
		shared bool
	}{
		{[]string{bin, "serve", "--service"}, true},
		{[]string{bin, "serve", "--stdio", "--port", "0"}, false}, // the private one of `opencode --standalone`
		{[]string{bin, "--standalone"}, false},
		{[]string{bin}, false},
		{[]string{bin, "serve", "--port", "4096"}, false}, // started by the user's own command, for who names it
		{nil, false},
	} {
		if got := sharedOpenCode(c.argv); got != c.shared {
			t.Errorf("%q: shared %v, want %v", c.argv, got, c.shared)
		}
	}
}
