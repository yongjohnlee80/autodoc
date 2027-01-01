package crew

import (
	"errors"
	"slices"
	"testing"
)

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

// TestTheNearestOpenCodeIsFoundBelowWhatCantBeRead: a process that can be read is taken by its name,
// though nothing above it can be; "none" is not "can't tell".
func TestTheNearestOpenCodeIsFoundBelowWhatCantBeRead(t *testing.T) {
	type process struct {
		parent    int
		comm      string
		parentErr error
		argv      []string
		argvErr   error
	}
	denied := errors.New("access denied")
	shared := []string{`C:\Tools\OpenCode.EXE`, "serve", "--service"}
	for _, c := range []struct {
		name string
		tree map[int]process
		want []string
		err  error
	}{
		{"its own parent can't be opened, as on Windows", map[int]process{9: {parent: 8}, 8: {comm: "OpenCode.EXE", parentErr: denied, argv: shared}}, shared, nil},
		{"known by its argv[0] alone", map[int]process{9: {parent: 8}, 8: {parentErr: denied, argv: shared}}, shared, nil},
		{"its command line can't be read", map[int]process{9: {parent: 8}, 8: {parent: 1, comm: "opencode", argvErr: denied}}, nil, denied},
		{"another program, and nothing above it can be read", map[int]process{9: {parent: 8}, 8: {comm: "node", parentErr: denied, argv: []string{"node"}}}, nil, denied},
		{"another user's, known by its name, is passed over", map[int]process{9: {parent: 8}, 8: {parent: 7, comm: "login", argvErr: denied}, 7: {parent: 1, comm: "opencode", argv: shared}}, shared, nil},
		{"none", map[int]process{9: {parent: 8}, 8: {parent: 0, comm: "sh", argv: []string{"sh"}}}, nil, nil},
	} {
		got, err := nearestCommandOf(9, "opencode",
			func(pid int) (int, string, error) { p := c.tree[pid]; return p.parent, p.comm, p.parentErr },
			func(pid int) ([]string, error) { p := c.tree[pid]; return p.argv, p.argvErr })
		if !slices.Equal(got, c.want) || !errors.Is(err, c.err) {
			t.Errorf("%s: %q, %v; want %q, %v", c.name, got, err, c.want, c.err)
		}
	}
}
