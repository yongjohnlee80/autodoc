package tui

import "runtime"

// stackRoom is the frame withStackRoom holds: the most the compiler keeps on a stack.
const stackRoom = 128 << 10

// withStackRoom runs f with well over 100 KB of its goroutine's stack free below it, so a read
// through a nil pointer in f is a Go panic on Windows too. Windows writes a fault's record on the
// goroutine's own stack before Go recovers it, nearly 13 KB on a processor with AMX, where Go keeps
// 4 KB (golang/go#81238, not fixed in 1.26.12). With less than that left, the runtime ends the
// process, "exception dispatched below goroutine stack bottom", or, unnoticed, the memory below
// the stack is overwritten: nothing is recovered, no unsaved text kept, no report written.
//
// The frame held here makes the stack 256 KB at least, and keeps the collector from shrinking it
// while f runs. It lowers the risk, for this goroutine alone: a call deep enough to use nearly all
// of that room can still fault too near the end, and other goroutines have what Go gives them. It
// can go once AutoDoc is built with a Go that reserves enough.
//
//go:noinline
func withStackRoom(f func()) {
	var room [stackRoom]byte
	f()
	runtime.KeepAlive(&room)
}
