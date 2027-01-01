//go:build !gui

package main

// hasWindow is whether this build can open a window: the terminal version, which Homebrew installs on
// Linux, can't, so it runs in the terminal with no --tui.
var hasWindow = false
