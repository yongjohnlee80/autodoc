//go:build linux && !gui

package tui

// newSurfaceSink is the terminal build's sink: the card's picture, where the terminal shows one
// (pluginsurface_cells.go).
func (pl *plugins) newSurfaceSink() (surfaceSink, any, bool) { return pl.newCellSurfaceSink() }
