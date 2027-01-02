//go:build windows

package opener

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestOpenHandsTheFileOver: a file is opened by what its kind is opened with, whatever its path holds; a
// batch file's is cmd, which runs it. One that isn't there is an error.
func TestOpenHandsTheFileOver(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a & b, 한글")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file, mark := filepath.Join(dir, "the file.cmd"), filepath.Join(dir, "opened")
	if err := Open(context.Background(), file); err == nil {
		t.Error("opening a file that isn't there gave no error")
	}
	if err := os.WriteFile(file, []byte("@type nul > \"%~dp0opened\"\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Open(context.Background(), file); err != nil {
		t.Fatalf("Open = %v", err)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(mark); err == nil {
			return
		}
	}
	t.Error("the file was never opened")
}
