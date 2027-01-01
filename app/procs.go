package app

import (
	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/proctree"
)

// The crew asks this program for what it can't read itself, on Windows: when a process was made, what
// started it, and its command line.
func init() {
	crew.ProcMade, crew.ProcParent, crew.ProcCommand = proctree.Made, proctree.Parent, proctree.Command
}
