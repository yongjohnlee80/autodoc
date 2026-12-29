package tui

import "runtime"

// stackRoom is the frame withStackRoom holds: the most Go's compiler keeps on a stack for one
// variable (a build with -gcflags=-smallframes would put it on the heap; AutoDoc's are not).
const stackRoom = 128 << 10

// withStackRoom runs f, called near the top of its goroutine's stack, with well over 100 KB of the
// stack free below it, so a read through a nil pointer in f is a Go panic on Windows too. Windows
// writes a fault's record on the goroutine's own stack before Go recovers it, nearly 13 KB on a
// processor with AMX, where Go keeps 4 KB (golang/go#81238, not fixed in 1.26.12). With less than
// that left, the runtime ends the process, "exception dispatched below goroutine stack bottom", and
// nothing is recovered, no unsaved text kept, no report written; or the memory below the stack is
// overwritten unnoticed.
//
// With the frame held here the stack is 256 KB at least while f runs: a stack doubles as it grows,
// and the collector halves one only where what is in use, this frame too, is under a quarter of
// it. It lowers the risk, for this goroutine alone: what f's calls use comes out of the room, so one
// deep enough can still fault too near the end, and other goroutines have what Go gives them. It
// can go once AutoDoc is built with a Go that reserves enough.
//
//go:noinline
func withStackRoom(f func()) {
	var room [stackRoom]byte
	f()
	runtime.KeepAlive(&room)
}
