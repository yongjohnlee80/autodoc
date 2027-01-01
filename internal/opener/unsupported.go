//go:build !(linux || darwin || windows)

package opener

// This OS has no implementation of opener's per-OS half (opener_unix.go, opener_windows.go): a port
// adds its file.
var _ = openerIsNotImplementedOnThisOS
