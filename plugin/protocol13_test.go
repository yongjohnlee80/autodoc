package plugin

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
)

// PROTOCOL 13: a card with every key, and a surface that shows its cells in turn.

// What 13 adds to a key crosses the wire, and a key without it is the map it always was: an earlier plugin is
// sent nothing new.
func TestAProtocol13KeyCrossesTheWire(t *testing.T) {
	for _, k := range []Key{
		{Key: "a", Text: "a"},
		{Key: "Super", Super: true, Kind: "press"},
		{Key: "Esc", Ctrl: true, Alt: true, Shift: true, Kind: "release"},
	} {
		if got, err := ReadKey(KeyParams(k)); err != nil || got != k {
			t.Errorf("key %+v became %+v (%v)", k, got, err)
		}
	}
	want := map[string]any{"key": "a", "text": "a", "ctrl": false, "alt": false, "shift": false}
	if got := KeyParams(Key{Key: "a", Text: "a"})[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("a plain key is sent as %v; want %v", got, want)
	}
	info := SurfaceInfo{Gen: 1, W: 8, H: 4, Scale: 2, Releases: true}
	if got, err := ReadSurface(SurfaceParams(info)); err != nil || !got.Releases {
		t.Errorf("a surface that tells releases became %+v (%v)", got, err)
	}
	if _, ok := SurfaceParams(SurfaceInfo{Gen: 1, W: 8, H: 4, Scale: 2})[0].(map[string]any)["releases"]; ok {
		t.Error("a surface that tells no releases says so to a plugin that never asked")
	}
}

// pasting takes a paste as protocol 10 has it, and chordPasting the chord that asked for it too.
type pasting struct{ recorder }

func (p *pasting) Paste(text string) { p.add("paste " + text) }

type chordPasting struct{ pasting }

func (p *chordPasting) PasteKey(text string, k Key) {
	p.add(fmt.Sprintf("paste %s with %s %s ctrl=%v", text, k.Key, k.Kind, k.Ctrl))
}

// A paste asked for with a chord goes to the KeyPaster with that chord, and one that came without to the
// Paster. A plugin that is a Paster alone is given every paste's text.
func TestAPasteComesWithTheChordThatAskedForIt(t *testing.T) {
	chord := Key{Key: "v", Ctrl: true, Kind: "press"}
	both, plain := &chordPasting{}, &pasting{}
	for _, c := range []struct {
		h     Handler
		calls func() []string
		want  []string
	}{
		{both, both.all, []string{"open 10x5  ", "paste one with v press ctrl=true", "paste two", "close"}},
		{plain, plain.all, []string{"open 10x5  ", "paste one", "paste two", "close"}},
	} {
		hs := start(t, c.h)
		hs.send(t, MethodOpen, OpenParams(Open{Protocol: 13, Width: 10, Height: 5}))
		hs.next(t)
		hs.send(t, MethodPaste, PasteKeyParams("one", chord))
		hs.send(t, MethodPaste, PasteParams("two"))
		hs.send(t, MethodClose, EmptyParams())
		if err := hs.served(t); err != nil {
			t.Fatal(err)
		}
		if got := c.calls(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%T: the plugin's calls:\n got %q\nwant %q", c.h, got, c.want)
		}
	}
}

// Showing the cells needs a surface, and a host that knows the verb.
func TestShowingTheCellsNeedsASurfaceAtProtocol13(t *testing.T) {
	p := &Peer{}
	p.protocol.Store(13)
	if err := p.SurfaceShown(false); !errors.Is(err, ErrNoSurface) {
		t.Errorf("without a surface: %v; want ErrNoSurface", err)
	}
	p.surface = &Surface{}
	p.protocol.Store(12)
	if err := p.SurfaceShown(false); !errors.Is(err, ErrNoForm) {
		t.Errorf("at protocol 12: %v; want ErrNoForm", err)
	}
	for _, shown := range []bool{true, false} {
		if got, err := ReadSurfaceShown(SurfaceShownParams(shown)); err != nil || got != shown {
			t.Errorf("shown %v became %v (%v)", shown, got, err)
		}
	}
	if _, err := ReadSurfaceShown(EmptyParams()); err == nil {
		t.Error("host.surface.shown without shown was taken")
	}
}

// A message without its map, from a host or a plugin that is another program, is refused and not read as empty.
func TestAProtocol13MessageWithoutItsMapIsRefused(t *testing.T) {
	for _, params := range [][]any{nil, {}, {"text"}, {true}} {
		if shown, err := ReadSurfaceShown(params); !errors.Is(err, ErrParams) || shown {
			t.Errorf("host.surface.shown %v: %v, %v", params, shown, err)
		}
		if text, key, err := ReadPasteKey(params); !errors.Is(err, ErrParams) || text != "" || key != nil {
			t.Errorf("plugin.paste %v: %q, %v, %v", params, text, key, err)
		}
	}
}
