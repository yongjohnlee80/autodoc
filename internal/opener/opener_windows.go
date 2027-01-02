//go:build windows

package opener

import (
	"context"
	"runtime"
	"syscall"

	"golang.org/x/sys/windows"
)

// Open hands what, a file's full path or an address, to the desktop's default app for it, as a double
// click in Explorer does, so a program or a batch file is run. Windows asks for an app itself where a
// file's kind has none. An error is a hand-over that failed at once.
func Open(ctx context.Context, what string) error {
	file, err := windows.UTF16PtrFromString(what)
	if err != nil {
		return err
	}
	return handOver(ctx, func() error {
		// the shell may hand over to an extension of its own, a COM object, which needs this thread set up
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
		if err == nil || err == syscall.Errno(windows.S_FALSE) { // S_FALSE: it was, and counts this one too
			defer windows.CoUninitialize()
		}
		return windows.ShellExecute(0, nil, file, nil, nil, windows.SW_SHOWNORMAL)
	})
}
