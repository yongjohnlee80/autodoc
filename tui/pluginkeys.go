package tui

import (
	"errors"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/yongjohnlee80/autodoc/plugin"
	tuicore "github.com/yongjohnlee80/golib/tui"
)

// A CARD WITH EVERY KEY (docs/decisions/plugins.md#a-surface-with-every-key): a run whose manifest says
// [surface] keys = "all" is sent what the keyboard does while its card shows its pixels and has the keys. What
// this file promises the plugin:
//
//   - every key but those that leave the card (hostKey), Esc included;
//   - one release for each press, of a key under the press's own name, and of a pointer's button wherever the
//     pointer is by then, also when the card stops being sent them first;
//   - a paste chord with the clipboard's text, in its place among the keys.
//
// And it keeps the clipboard for the user: the plugin writes it only while the user is at the card
// (mayWriteClipboard).
//
// Everything here is the loop's.

// cardKeys is what such a card holds: its view's (pluginView.keys).
type cardKeys struct {
	taking bool // the card is sent every key now (syncKeys)
	// down are the keys whose press the plugin was sent, by golib's code; at are its pointer's buttons, each
	// with where the pointer was last. Both are released when the card stops taking
	down map[rune]plugin.Key
	at   map[string]plugin.SurfacePointer
	// dropped are the keys whose press was not sent: their release isn't either
	dropped map[rune]bool
	paste   *cardPaste // the paste that waits for the clipboard; nil for none
}

// cardPaste is a paste chord that waits for the clipboard's text, and the keys that came after it.
type cardPaste struct {
	key  tuicore.KeyEvent
	held []tuicore.KeyEvent
}

const (
	// pasteWait is how long a paste chord waits for the clipboard.
	pasteWait = time.Second
	// maxHeldKeys bounds the keys that wait behind a paste: more than anybody types in pasteWait. They go to the
	// plugin at once, in a terminal each with a release, and have to fit in its queue (pluginQueue).
	maxHeldKeys = 100
)

const _ = uint(pluginQueue - 2*(maxHeldKeys+1)) // doesn't compile when they wouldn't fit

// errPasteOvertaken is a paste given up because more keys came behind it than wait.
var errPasteOvertaken = errors.New("too many keys came before the clipboard answered")

// pixels is whether the run has a surface and shows it. Its plugin may show the card's cells instead
// (host.surface.shown, protocol 13).
func (r *pluginRun) pixels() bool { return r != nil && r.surface != nil && !r.cells }

// takesKeys is whether the card is to be sent every key.
func (v *pluginView) takesKeys() bool {
	r := v.run
	return r.pixels() && r.e.m.Surface.AllKeys() && r.focused && !r.hidden && !r.closing && v.surfaceMode()
}

// mayWriteClipboard is whether r, which was shown here when it asked, may write the clipboard now: not once another
// run has its place. For a card with every key the text comes from the other machine, which could put a command
// there just before the user pastes into a terminal here: it may only while the user is at the picture.
func (v *pluginView) mayWriteClipboard(r *pluginRun) bool {
	return v.run == r && (!r.e.m.Surface.AllKeys() || v.takesKeys() && !v.pl.away)
}

// Init has the view hear when the whole window, or terminal, loses the keyboard and has it again, wherever the keys
// are in it: a card that gets them while the user is in another program doesn't have the user.
func (v *pluginView) Init(ctx *tuicore.Context) {
	v.Base.Init(ctx)
	tuicore.SubscribeScoped(ctx, func(e tuicore.FocusEvent) {
		if e.Terminal {
			v.pl.away = !e.Gained
		}
	})
}

// syncKeys makes the keyboard what takesKeys says: at each event, and after each change of what it reads. In a
// window the keys are then golib's raw ones, which tell every press and release and keep no chord for the window.
func (v *pluginView) syncKeys() {
	take := v.takesKeys()
	if !take {
		v.releaseKeys()
	}
	if take == v.keys.taking {
		return
	}
	v.keys.taking = take
	if k, ok := v.pl.rawKeyboard(); ok {
		k.SetRawKeys(take)
	}
}

// rawKeyboard is a window's keyboard, which can tell every press and release (golib's gui.Backend). A terminal
// has none.
type rawKeyboard interface{ SetRawKeys(on bool) }

func (pl *plugins) rawKeyboard() (rawKeyboard, bool) {
	if pl == nil {
		return nil, false
	}
	if pl.keyboard != nil {
		return pl.keyboard, true
	}
	k, ok := pl.c.SurfaceBackend().(rawKeyboard)
	return k, ok
}

// rawKeysHere is whether the keys come with their releases.
func (pl *plugins) rawKeysHere() bool { _, ok := pl.rawKeyboard(); return ok }

// releaseKeys releases what is down, and gives up a paste that waits, with the keys behind it: the user is not
// at the card any more. In the order of their codes: a modifier goes after the keys it was held for.
func (v *pluginView) releaseKeys() {
	v.keys.paste, v.keys.dropped = nil, nil
	for _, code := range slices.Sorted(maps.Keys(v.keys.down)) {
		v.releaseKey(code)
	}
	v.releaseButtons()
}

// releaseButtons releases the pointer's buttons where the pointer was last.
func (v *pluginView) releaseButtons() {
	for _, button := range slices.Sorted(maps.Keys(v.keys.at)) {
		p, ok := v.keys.at[button]
		if !ok { // the release before it found a plugin that doesn't read, and ended its run
			return
		}
		p.Kind, p.Button, p.Count, p.DX, p.DY = "release", button, 0, 0, 0
		v.sendPointer(p)
	}
}

// sendKey sends k, when there is a run to send it to.
func (v *pluginView) sendKey(k plugin.Key, kind string) {
	if v.run != nil {
		k.Kind = kind
		v.run.send(plugin.MethodKey, plugin.KeyParams(k))
	}
}

func (v *pluginView) releaseKey(code rune) {
	if k, ok := v.keys.down[code]; ok {
		delete(v.keys.down, code)
		v.sendKey(k, "release")
	}
}

// pressed notes k as down; told is false for a key that was down already.
func (v *pluginView) pressed(code rune, k plugin.Key) (told bool) {
	if _, ok := v.keys.down[code]; ok {
		return false
	}
	if v.keys.down == nil {
		v.keys.down = map[rune]plugin.Key{}
	}
	v.keys.down[code] = k
	delete(v.keys.dropped, code)
	return true
}

// takeKey is a key event of a card that takes every key.
func (v *pluginView) takeKey(e tuicore.KeyEvent) {
	if v.run == nil { // it ended at a key before this one
		return
	}
	if p := v.keys.paste; p != nil {
		if len(p.held) < maxHeldKeys {
			p.held = append(p.held, e)
			return
		}
		// none is thrown away, as it may be a release: the chord is given up, and the keys have their turn
		v.clipboardRead(p, "", errPasteOvertaken)
		v.takeKey(e)
		return
	}
	if e.Kind == tuicore.KeyRelease {
		v.keyReleased(e.Code)
		return
	}
	k, ok := cardKey(e)
	if !ok {
		return
	}
	if isPasteKey(e) && !v.isDown(e.Code) && v.askClipboard(e) {
		return
	}
	v.pressKey(e.Code, k)
	if !v.pl.rawKeysHere() { // a terminal tells the releases of some keys alone: each press brings its own
		v.releaseKey(e.Code)
	}
}

func (v *pluginView) isDown(code rune) bool { _, ok := v.keys.down[code]; return ok }

func (v *pluginView) pressKey(code rune, k plugin.Key) {
	if v.pressed(code, k) {
		v.sendKey(k, "press")
	} else {
		v.sendKey(k, "repeat")
	}
}

// keyReleased is the release of the key that golib calls code. The window names a key by the symbol it types, so
// one that was pressed with Shift and let go without has another name by then: a symbol that is not down releases
// every one that is, rather than leave its key held.
func (v *pluginView) keyReleased(code rune) {
	switch {
	case v.keys.dropped[code]:
		delete(v.keys.dropped, code)
	case v.isDown(code):
		v.releaseKey(code)
	case symbol(code):
		for _, c := range slices.Sorted(maps.Keys(v.keys.down)) {
			if symbol(c) {
				v.releaseKey(c)
			}
		}
	}
}

// symbol is whether code is a key that types something, and not one that golib names.
func symbol(code rune) bool {
	return code > ' ' && code < tuicore.KeyInsert && plugin.KeyName(code) == ""
}

// askClipboard has e, a paste chord, wait for the clipboard: false where that can't be asked, and e is a key
// like any other.
func (v *pluginView) askClipboard(e tuicore.KeyEvent) bool {
	ctx := v.Context()
	if ctx == nil {
		return false
	}
	p := &cardPaste{key: e}
	_, err := ctx.ReadClipboard(pasteWait, func(_ tuicore.ClipboardRead, text string, err error) { v.clipboardRead(p, text, err) })
	if err != nil {
		if errors.Is(err, tuicore.ErrClipboardUnsupported) && v.run != nil && !v.run.noClipboard {
			v.run.noClipboard = true // once a run
			v.pl.c.Notify(v.pl.c.Trf("autodoc.notice.pluginkeys.no_clipboard_here", v.pl.pluginTitle(v.run.e.m.Name)))
		}
		return false
	}
	v.keys.paste = p
	return true
}

// clipboardRead is the clipboard's answer to p: the paste goes, then the keys that waited behind it. An answer
// to a paste that was given up does nothing. One that failed drops the chord: pressed without its text it would
// paste whatever was there before.
func (v *pluginView) clipboardRead(p *cardPaste, text string, err error) {
	if v.keys.paste != p {
		return
	}
	v.keys.paste = nil
	k, _ := cardKey(p.key)
	if err != nil {
		v.drop(p.key.Code)
		why := v.pl.c.Trf("autodoc.notice.pluginkeys.paste_failed", v.pl.pluginTitle(v.run.e.m.Name), err.Error())
		if errors.Is(err, errPasteOvertaken) {
			why = v.pl.c.Trf("autodoc.notice.pluginkeys.paste_overtaken", v.pl.pluginTitle(v.run.e.m.Name))
		}
		v.pl.c.Notify(why)
	} else {
		k.Kind = "press"
		if v.sendPaste(plugin.PasteKeyParams(text, k)) {
			v.pressed(p.key.Code, k)
			if !v.pl.rawKeysHere() {
				v.releaseKey(p.key.Code)
			}
		} else {
			v.drop(p.key.Code)
		}
	}
	for _, e := range p.held { // another paste among them has the rest wait behind it
		v.takeKey(e)
	}
}

// drop notes that the press of code was not sent: its release isn't either.
func (v *pluginView) drop(code rune) {
	if v.keys.dropped == nil {
		v.keys.dropped = map[rune]bool{}
	}
	v.keys.dropped[code] = true
}

// sendPaste sends a plugin.paste, unless it is longer than one message can be: that would end the link, and the
// plugin with it. The user is told.
func (v *pluginView) sendPaste(params []any) bool {
	if n, err := plugin.EncodedSize(plugin.MethodPaste, params); err != nil || n > plugin.MaxMessageBytes {
		v.pl.c.Notify(v.pl.c.Trf("autodoc.notice.pluginkeys.paste_too_long", v.pl.pluginTitle(v.run.e.m.Name)))
		return false
	}
	v.run.send(plugin.MethodPaste, params)
	return true
}

// isPasteKey is whether e is a chord that pastes: Ctrl+V or Ctrl+Shift+V.
func isPasteKey(e tuicore.KeyEvent) bool {
	if e.Code != 'v' && e.Code != 'V' {
		return false
	}
	return e.Mods&(tuicore.ModCtrl|tuicore.ModAlt|tuicore.ModSuper) == tuicore.ModCtrl
}

// modifierKeys are the modifiers pressed alone, which have no side.
var modifierKeys = map[rune]string{
	tuicore.KeyLeftControl: "Ctrl", tuicore.KeyRightControl: "Ctrl", tuicore.KeyLeftAlt: "Alt", tuicore.KeyRightAlt: "Alt",
	tuicore.KeyLeftShift: "Shift", tuicore.KeyRightShift: "Shift", tuicore.KeyLeftSuper: "Super", tuicore.KeyRightSuper: "Super",
}

// cardKey is e as a card with every key is told it: false for a key that the protocol doesn't name.
func cardKey(e tuicore.KeyEvent) (plugin.Key, bool) {
	e.Text = "" // a key, and not what it types
	k := plugin.Key{}
	switch name := modifierKeys[e.Code]; {
	case name != "":
		k.Key = name
	case e.Code == tuicore.KeyEscape:
		k.Key = "Esc"
	default:
		var ok bool
		if k, ok = pluginKey(e); !ok {
			return plugin.Key{}, false
		}
	}
	k.Ctrl, k.Alt, k.Shift, k.Super = e.Mods&tuicore.ModCtrl != 0, e.Mods&tuicore.ModAlt != 0, e.Mods&tuicore.ModShift != 0, e.Mods&tuicore.ModSuper != 0
	return k, true
}

// sendPointer sends p. For a card with every key it keeps which buttons are down, and where, and holds the pointer
// while one is: its motion and its release come from off the card too.
func (v *pluginView) sendPointer(p plugin.SurfacePointer) {
	r := v.run
	if r == nil {
		clear(v.keys.at)
		return
	}
	if r.e.m.Surface.AllKeys() {
		v.holdPointer(p)
	}
	r.send(plugin.MethodSurfacePointer, plugin.SurfacePointerParams(p))
}

func (v *pluginView) holdPointer(p plugin.SurfacePointer) {
	k, ctx := &v.keys, v.Context()
	switch p.Kind {
	case "press":
		if k.at == nil {
			k.at = map[string]plugin.SurfacePointer{}
		}
		if len(k.at) == 0 && ctx != nil {
			ctx.CapturePointer() // refused: a release off the card is lost, and the next syncKeys makes up for it
		}
		k.at[p.Button] = p
	case "release":
		_, held := k.at[p.Button]
		delete(k.at, p.Button)
		if held && len(k.at) == 0 && ctx != nil {
			ctx.ReleasePointer()
		}
	case "move":
		for b := range k.at {
			k.at[b] = p
		}
	}
}

// surfaceShown is host.surface.shown.
func (r *pluginRun) surfaceShown(shown bool) {
	if r.closing || r.surface == nil || r.cells == !shown {
		return
	}
	r.cells = !shown
	if r.view != nil {
		r.view.syncKeys()
		r.view.MarkDirty()
	}
}

// resizeHidden tells the surface's owner the size its pixels would have, as the card's cells are painted in
// their place: a plugin makes its next picture, or asks for it, at the size it will have. The rest of the
// geometry is as last painted. A surface that was never painted has none yet.
func (v *pluginView) resizeHidden(sz tuicore.Size) {
	ctx := v.Context()
	if ctx == nil || v.run.surface == nil || !v.run.cells || v.lastSurface.Scale == 0 {
		return
	}
	cp := surfaceCellPixels(ctx)
	g := v.lastSurface
	g.W, g.H = float32(sz.W)*cp.W, float32(sz.H)*cp.H
	// the window's own paint divides once where this multiplies a rounded cell: less than half a dp is no new size
	if math.Abs(float64(g.W-v.lastSurface.W)) < .5 && math.Abs(float64(g.H-v.lastSurface.H)) < .5 {
		return
	}
	v.lastSurface = g
	v.run.surface.Resize(g)
}
