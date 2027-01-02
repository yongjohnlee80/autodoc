//go:build linux || darwin

package opener

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An opener that fails at once is an error; one still running after the grace (xdg-open running
// the app itself, as on Hyprland) is the app: success, and it is left running, not killed.
func TestTheOpenerLeavesTheAppRunning(t *testing.T) {
	if err := start(context.Background(), "false"); err == nil {
		t.Error("an opener that fails at once gave no error")
	}
	mark := filepath.Join(t.TempDir(), "survived")
	begun := time.Now()
	// the "app": runs past the grace, then marks that it was not killed
	err := start(context.Background(), "sh", "-c", `sleep 3; touch "$1"`, "sh", mark)
	if err != nil {
		t.Fatalf("a running app reported %v", err)
	}
	if d := time.Since(begun); d < grace || d > grace+time.Second {
		t.Errorf("returned after %v, want the grace (%v)", d, grace)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(mark); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("the app was killed: it never finished")
}

// TestAnOpenerThatCantStartOrIsCancelled: an opener that can't start is an error; one whose context
// ends before it fails or the grace passes is left to run, without waiting out the grace.
func TestAnOpenerThatCantStartOrIsCancelled(t *testing.T) {
	if err := start(context.Background(), filepath.Join(t.TempDir(), "no-such-opener")); err == nil {
		t.Error("an opener that can't start gave no error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	begun := time.Now()
	if err := start(ctx, "sleep", "1"); err != nil {
		t.Errorf("an opener whose context ended: %v; want it left to run", err)
	}
	if d := time.Since(begun); d >= grace {
		t.Errorf("returned after %v: want the context's end, before the grace (%v)", d, grace)
	}
}
