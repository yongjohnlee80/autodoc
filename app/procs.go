package app

import (
	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/internal/proctree"
)

// The crew asks this program for what it can't read itself: when a process was made, on Windows.
func init() { crew.ProcMade = proctree.Made }
