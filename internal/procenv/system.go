package procenv

import "runtime"

// System is the system this runs on, as Go names it: "linux", "darwin", "windows". It is for what
// holds on a system only because somebody has shown it there, and for no branch of AutoDoc's own.
const System = runtime.GOOS
