package layout

import (
	"bytes"
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/tui"
)

// TestMain: AutoDoc's layout keeps every line it had, in its order, with the pieces between; and a
// place that is gone, or there twice, is an error that names the piece.
func TestMain(t *testing.T) {
	for _, window := range []bool{false, true} {
		own := tui.MainQML(window)
		got, err := Main(own)
		if err != nil {
			t.Fatal(err)
		}
		rest := got
		for _, p := range pieces {
			if n := bytes.Count(got, p.qml); n != 1 {
				t.Errorf("window %v: %s is in it %d times", window, p.what, n)
			}
			rest = bytes.Replace(rest, p.qml, nil, 1)
		}
		if !bytes.Equal(rest, own) {
			t.Errorf("window %v: without the pieces it is not AutoDoc's layout", window)
		}
		for _, p := range pieces {
			for n, src := range map[string][]byte{"0": bytes.Replace(own, []byte(p.before), nil, 1), "2": append(bytes.Clone(own), p.before...)} {
				if _, err := Main(src); err == nil || !strings.Contains(err.Error(), n+" places for "+p.what) {
					t.Errorf("%s places for %s: %v", n, p.what, err)
				}
			}
		}
	}
}
