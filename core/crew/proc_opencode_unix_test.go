//go:build linux || darwin

package crew

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestUnderSharedOpenCodeAsksTheNearestOne: this test run again under stand-ins for OpenCode, a shell
// by the name of opencode with OpenCode 2.5.1's words on its command line.
func TestUnderSharedOpenCodeAsksTheNearestOne(t *testing.T) {
	if os.Getenv("CREW_UNDER_OPENCODE_CHILD") == "1" {
		if UnderSharedOpenCode() {
			_, _ = os.Stdout.WriteString("answer: shared\n")
		} else {
			_, _ = os.Stdout.WriteString("answer: not shared\n")
		}
		return
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	oc := filepath.Join(t.TempDir(), "opencode")
	if err := os.Symlink(sh, oc); err != nil {
		t.Fatal(err)
	}
	// each script runs the next program as a child, not by exec: `; true` keeps the shell there
	const (
		run     = `"$SELF" -test.run "^TestUnderSharedOpenCodeAsksTheNearestOne$"; true`
		private = `"$OC" -c "$RUN" oc serve --stdio --port 0; true`
		between = `sh -c "$RUN" a-shell; true`
	)
	for _, c := range []struct {
		name string
		argv []string
		want string
	}{
		{"the shared server's child", []string{oc, "-c", run, "oc", "serve", "--service"}, "shared"},
		{"a shell between them", []string{oc, "-c", between, "oc", "serve", "--service"}, "shared"},
		{"an agent's private server", []string{oc, "-c", run, "oc", "serve", "--stdio", "--port", "0"}, "not shared"},
		{"a private server under the shared one", []string{oc, "-c", private, "oc", "serve", "--service"}, "not shared"},
	} {
		cmd := exec.Command(c.argv[0], c.argv[1:]...)
		cmd.Env = append(os.Environ(), "CREW_UNDER_OPENCODE_CHILD=1", "SELF="+os.Args[0], "OC="+oc, "RUN="+run)
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "answer: "+c.want+"\n") {
			t.Errorf("%s: %v, want %q:\n%s", c.name, err, c.want, out)
		}
	}
}
