//go:build gui

package relations

import (
	"image/color"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// englishf is id's English with its %1, %2 … filled by args.
func englishf(id string, args ...any) string { return feature.Fill(englishText(id), args...) }

// rgb is v (0xRRGGBB), opaque.
func rgb(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

// mapPrefs are preferences of the values v alone.
type mapPrefs map[string]string

func (p mapPrefs) Value(name string) string              { return p[name] }
func (mapPrefs) PanelGeometry(string, string) (int, int) { return 0, 0 }
