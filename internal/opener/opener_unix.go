//go:build linux || darwin

package opener

import (
	"context"
	"os/exec"
	"syscall"
)

// Open hands what, a file's full path or an address, to the desktop's default app for it. An error is an
// opener that failed at once.
func Open(ctx context.Context, what string) error { return start(ctx, command, what) }

// start runs command, in a session of its own and never killed. Where no desktop environment runs one
// (Hyprland, sway), xdg-open starts the app itself and returns only when it closes, so a timeout that
// killed it closed the app it had just opened.
func start(ctx context.Context, command string, args ...string) error {
	cmd := exec.Command(command, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return handOver(ctx, cmd.Wait)
}
