package tui

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yongjohnlee80/autodoc/plugin"
	tuicore "github.com/yongjohnlee80/golib/tui"
	tuikey "github.com/yongjohnlee80/golib/tui/key"
	"github.com/yongjohnlee80/golib/tui/style"
	widgetcore "github.com/yongjohnlee80/golib/tui/widget/core"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
)

// THE PLUGIN'S VIEW — a dialog plugin's latest frame, drawn in its dialog, and the keys passed to
// it (plugins.go).

type pluginCell struct {
	text string
	st   style.Style
}

// resolveFrame reads a frame's colours: an unknown one is the default, and counted.
func resolveFrame(rows []plugin.Row) (out [][]pluginCell, bad int) {
	out = make([][]pluginCell, len(rows))
	for i, row := range rows {
		cells := make([]pluginCell, 0, len(row))
		for _, run := range row {
			st, n := runStyle(run.Style)
			bad += n
			cells = append(cells, pluginCell{text: run.Text, st: st})
		}
		out[i] = cells
	}
	return out, bad
}

// runStyle is a run's style over the dialog's own: an empty colour, or "default", leaves the
// dialog's.
func runStyle(s plugin.Style) (style.Style, int) {
	st := style.New().Background(style.TokenPanel).Foreground(style.TokenForeground)
	bad := 0
	for _, c := range []struct {
		v  string
		fg bool
	}{{s.FG, true}, {s.BG, false}} {
		if c.v == "" || strings.EqualFold(strings.TrimSpace(c.v), "default") {
			continue
		}
		col, err := style.ParseColor(c.v)
		if err != nil {
			bad++
			continue
		}
		if c.fg {
			st = st.Foreground(col)
		} else {
			st = st.Background(col)
		}
	}
	return st.Bold(s.Bold).Italic(s.Italic).Underline(s.Underline), bad
}

// pluginView is the dialog's inside: the plugin's latest frame, and its keys. A modal dialog's is
// made with its run; a card's is its panel's PluginCard (pluginpanels.go), which shows each run of
// its plugin in turn, and nothing while none runs.
type pluginView struct {
	widgetcore.Base
	run          *pluginRun // nil: a card whose plugin is not running
	pl           *plugins
	card         string // the card plugin whose panel this is; "" for a modal dialog's
	w, h         int    // the size the manifest asks for
	fill         bool   // the height is the float's share of the screen ("80%"): take all of it
	sentW, sentH int    // the size last told to the plugin: plugin.open's, then each resize's
	laidW, laidH int
	menu         *editor.EditorMenu // a card's right-click menu
	// lastSurface is the geometry a pixel surface was last painted at (pluginsurface_gui.go)
	lastSurface surfaceGeometry
	// precise: the backend has told a scroll precisely (MouseEvent.ScrollX, ScrollY), so it tells
	// every one, and a wheel step that carries none adds nothing
	precise bool
	// dragRun is the run a protocol-12 left press went to, until the one release or cancel that
	// follows it (endDrag): the gesture is that run's, and a later run never hears of it. dragAt is
	// where the pointer last was in the gesture, a cancel's place.
	dragRun *pluginRun
	dragAt  tuicore.Point
	keys    cardKeys // what a card that is sent every key holds (pluginkeys.go)
}

// NativeView is a pixel surface's native view over the view's cells, where the window draws streams;
// ok false otherwise, and the cells are painted (docs/decisions/plugins.md#pixel-surfaces).
func (v *pluginView) NativeView() (any, bool) { return v.surfaceNative() }

// surfaceMode: the run has a pixel surface shown, so the pointer goes to it in dp. A terminal's
// surface whose pictures are off (pluginsurface_cells.go) shows the card's cells, as does one whose
// plugin asked for them (host.surface.shown), and the pointer goes to them as any card's does.
func (v *pluginView) surfaceMode() bool {
	if !v.run.pixels() {
		return false
	}
	return v.cellPicturesOf() == nil || v.cellSurfaceLive()
}

// PreciseScroll: a surface takes every precise scroll, the part a wheel step can't tell included
// (tuicore.PreciseScroller).
func (v *pluginView) PreciseScroll() bool { return v.surfaceMode() }

// surfacePointer is a mouse event on the surface as plugin.surface.pointer, in frame-local dp from
// the event's cell and its position inside the cell. false: an event the surface doesn't take.
func (v *pluginView) surfacePointer(m tuicore.MouseEvent) (plugin.SurfacePointer, bool) {
	ctx := v.Context()
	if ctx == nil {
		return plugin.SurfacePointer{}, false
	}
	cp := surfaceCellPixels(ctx)
	if ctx.CellPixels() == (tuicore.CellPixels{}) && m.SubX == 0 && m.SubY == 0 {
		m.SubX, m.SubY = .5, .5 // a terminal tells the cell alone: its middle is the nearest to where the pointer is
	}
	p := plugin.SurfacePointer{
		X: (float32(m.X) + m.SubX) * cp.W, Y: (float32(m.Y) + m.SubY) * cp.H, Count: m.Count,
		Ctrl: m.Mods&tuicore.ModCtrl != 0, Alt: m.Mods&tuicore.ModAlt != 0, Shift: m.Mods&tuicore.ModShift != 0,
		Super: m.Mods&tuicore.ModSuper != 0, T: time.Now().UnixNano(),
	}
	switch m.Kind {
	case tuicore.MousePress, tuicore.MouseRelease:
		p.Kind = map[bool]string{true: "press", false: "release"}[m.Kind == tuicore.MousePress]
		switch m.Button {
		case tuicore.MouseLeft:
			p.Button = "left"
		case tuicore.MouseMiddle:
			p.Button = "middle"
		case tuicore.MouseRight:
			p.Button = "right"
		default:
			return plugin.SurfacePointer{}, false
		}
	case tuicore.MouseMotion:
		p.Kind = "move"
	case tuicore.MouseWheel:
		p.Kind = "scroll"
		if m.ScrollX != 0 || m.ScrollY != 0 || m.Button == tuicore.MouseNone {
			v.precise = true
			// The precise scroll, in dp (docs/decisions/plugins.md#pixel-surfaces).
			p.DX, p.DY = m.ScrollX, m.ScrollY
			break
		}
		if v.precise {
			// a backend that tells scrolls precisely tells each on its first step: a later step of
			// the same scroll has no more to tell
			return plugin.SurfacePointer{}, false
		}
		// a backend with only steps: one step is a cell's height or width
		switch m.Button {
		case tuicore.WheelUp:
			p.DY = -cp.H
		case tuicore.WheelDown:
			p.DY = cp.H
		case tuicore.WheelLeft:
			p.DX = -cp.W
		case tuicore.WheelRight:
			p.DX = cp.W
		}
	default:
		return plugin.SurfacePointer{}, false
	}
	return p, true
}

var _ tuicore.Focusable = (*pluginView)(nil)

func (v *pluginView) AcceptsFocus() bool { return true }

// hostKey reports whether e is one of the keys a protocol-12 card leaves to the Window
// (CardHostKeys): F6 and Shift+F6, and maximize's when the card's window lists maximize, as the map
// binds them now. The window is the panel's (windowOf), so F11 is left to the Window exactly when
// the panel can be maximized; a later edit of the manifest changes neither until AutoDoc restarts.
func (v *pluginView) hostKey(e tuicore.KeyEvent) bool {
	chord, ok := tuikey.Of(e.Code, e.Mods, e.Text)
	if !ok {
		return false
	}
	candidates := tuikey.Candidates(chord)
	return slices.ContainsFunc(v.pl.c.CardHostKeys(v.pl.windowOf(v.card).Controls("maximize")), func(s tuikey.Seq) bool {
		return slices.Contains(candidates, s)
	})
}

// gestureAt is a protocol-12 gesture's pointer event of kind ("drag", "release" or "cancel") at p.
func (v *pluginView) gestureAt(kind string, p tuicore.Point) plugin.Pointer {
	return plugin.Pointer{Kind: kind, Button: "left", X: p.X, Y: p.Y, Count: 1}
}

// endDrag ends a protocol-12 gesture the view holds: a cancel to the run that saw the press (send
// drops it once that run is closing), and the capture given back.
func (v *pluginView) endDrag() {
	dr := v.dragRun
	if dr == nil {
		return
	}
	v.dragRun = nil
	dr.send(plugin.MethodPointer, plugin.PointerParams(v.gestureAt("cancel", v.dragAt)))
	if ctx := v.Context(); ctx != nil {
		ctx.ReleasePointer()
	}
}

// attach makes the view r's: a card's panel showing a run of its plugin. A gesture an earlier run
// holds ends with a cancel to it.
func (v *pluginView) attach(r *pluginRun) {
	if v.dragRun != r {
		v.endDrag()
	}
	if v.run != r { // what an earlier run was told is down is its own to have released, and not r's
		v.releaseKeys()
		v.run = nil
		v.syncKeys()
	}
	v.run, r.view = r, v
	v.sentW, v.sentH = 0, 0
	v.lastSurface = surfaceGeometry{} // r's surface has been told no geometry: its first paint tells it
	v.MarkDirty()
}

// detach leaves the view showing nothing, when it is r's.
func (v *pluginView) detach(r *pluginRun) {
	if v.run == r {
		v.endDrag()
		v.run = nil
		v.syncKeys()
		v.MarkDirty()
	}
}

// Layout is the manifest's size, within the screen's; the plugin is told a size it did not ask for.
// A card fills its panel.
func (v *pluginView) Layout(c tuicore.Constraints) tuicore.Size {
	w := min(max(v.w, c.MinW), c.MaxW)
	h := min(max(v.h, c.MinH), c.MaxH)
	if v.fill || v.card != "" && c.MaxH != tuicore.Unbounded {
		h = c.MaxH
	}
	if v.card != "" && c.MaxW != tuicore.Unbounded {
		w = c.MaxW
	}
	v.laidW, v.laidH = w, h
	if ctx := v.Context(); ctx != nil && v.run != nil && (!v.run.opened || w != v.sentW || h != v.sentH) {
		ctx.AfterLayout("plugin-resize", v.resized) // Layout itself sends nothing
	}
	return tuicore.Size{W: w, H: h}
}

// resized follows a layout: the first opens the plugin at the laid size, a later one that changed
// it is plugin.resize.
func (v *pluginView) resized() {
	r := v.run
	if r == nil {
		return
	}
	if !r.opened {
		v.sentW, v.sentH = v.laidW, v.laidH
		r.openAt(v.laidW, v.laidH)
		if r.focusOnOpen {
			r.focusOnOpen = false
			v.RequestFocus()
		}
		return
	}
	if v.laidW == v.sentW && v.laidH == v.sentH {
		return
	}
	v.sentW, v.sentH = v.laidW, v.laidH
	r.send(plugin.MethodResize, plugin.ResizeParams(v.laidW, v.laidH))
}

func (v *pluginView) Render(s tuicore.Surface) {
	sz := s.Size()
	base := style.New().Background(style.TokenPanel).Foreground(style.TokenForeground)
	s.Fill(tuicore.Rect{W: sz.W, H: sz.H}, " ", base)
	if v.run == nil {
		return
	}
	if v.cellSurfaceLive() { // a terminal's surface: its picture covers the card (Image)
		v.paintCellSurface(sz)
		return
	}
	v.resizeHidden(sz)
	v.run.mu.Lock()
	frame := v.run.frame
	v.run.mu.Unlock()
	for y, row := range frame {
		if y >= sz.H {
			break
		}
		x := 0
		for _, c := range row {
			// a grapheme cluster at a time, as plugin.Frame placed it: an accent written as a
			// combining mark, a ZWJ emoji or a flag is one character, not several
			for g := range tuicore.Graphemes(c.text) {
				if x >= sz.W {
					break
				}
				s.SetCell(x, y, g, c.st)
				x += max(s.StringWidth(g), 1) // a lone zero-width cluster still takes a column
			}
		}
	}
}

// RequestFocus gives the card the keys: a card started by its command, or one already open.
func (v *pluginView) RequestFocus() {
	if ctx := v.Context(); ctx != nil {
		ctx.RequestFocus()
	}
}

// HandleEvent: Esc closes a dialog, or leaves a card's panel to close it (its Drawer's Esc); every
// other key is the plugin's, q included: a card's q is the plugin's to give, through host.close. A
// card is told when it takes the keys (a click, or its command) and gives them back, and a right
// press on it opens its menu. A card with every key is pluginkeys.go's while it shows its pixels.
func (v *pluginView) HandleEvent(ev tuicore.Event) bool {
	r := v.run
	v.syncKeys()
	if _, ok := ev.(tuicore.PointerCaptureLostEvent); ok {
		v.releaseButtons()
		if dr := v.dragRun; dr != nil {
			// the host took the pointer back (the panel closed, a menu opened): a cancel, never a
			// release, which would click where the pointer happens to be
			v.dragRun = nil
			dr.send(plugin.MethodPointer, plugin.PointerParams(v.gestureAt("cancel", v.dragAt)))
		}
		return false
	}
	if m, ok := ev.(tuicore.MouseEvent); ok && r != nil && v.dragRun == r &&
		(m.Kind == tuicore.MouseMotion || m.Kind == tuicore.MouseRelease && m.Button == tuicore.MouseLeft) {
		// the gesture's motion and its release, before anything else reads the pointer (a pixel
		// surface shown mid-gesture included: the gesture began on the cells, and ends there),
		// wherever the pointer is: unclamped, off the view included (golib keeps a captured
		// event's coordinates). Another button's release never ends a left drag. A motion within
		// the cell the gesture was last in sends nothing: a window reports several a cell.
		at := tuicore.Point{X: m.X, Y: m.Y}
		if m.Kind == tuicore.MouseMotion {
			if at != v.dragAt {
				v.dragAt = at
				r.send(plugin.MethodPointer, plugin.PointerParams(v.gestureAt("drag", at)))
			}
			return true
		}
		v.dragRun, v.dragAt = nil, at // before the capture goes: giving it back is no cancel
		r.send(plugin.MethodPointer, plugin.PointerParams(v.gestureAt("release", at)))
		v.Context().ReleasePointer()
		return true
	}
	if m, ok := ev.(tuicore.MouseEvent); ok && v.surfaceMode() {
		hostMenu := r.e.m.Surface == nil || r.e.m.Surface.ContextMenu != "plugin"
		if v.card != "" && hostMenu && m.Kind == tuicore.MousePress && m.Button == tuicore.MouseRight && m.Mods.Chord() == 0 {
			return v.openMenu(tuicore.Point{X: m.X, Y: m.Y})
		}
		if p, ok := v.surfacePointer(m); ok {
			v.sendPointer(p)
			return true
		}
		return m.Kind == tuicore.MouseWheel // a wheel over the surface is its own, sent or not
	}
	// a surface that shows its cells for now has a form in them, and a form has fields
	if p, ok := ev.(tuicore.PasteEvent); ok && (v.surfaceMode() || r != nil && r.surface != nil && r.cells) && (r.e.m.Modal() || r.focused) {
		v.sendPaste(plugin.PasteParams(p.Text))
		return true
	}
	if m, ok := ev.(tuicore.MouseEvent); ok {
		if v.card != "" && m.Kind == tuicore.MousePress && m.Button == tuicore.MouseRight && m.Mods.Chord() == 0 {
			return v.openMenu(tuicore.Point{X: m.X, Y: m.Y})
		}
		if r != nil && r.e.m.Protocol >= 6 && m.Mods.Chord() == 0 &&
			m.X >= 0 && m.X < v.laidW && m.Y >= 0 && m.Y < v.laidH {
			p := plugin.Pointer{X: m.X, Y: m.Y, Count: min(max(m.Count, 1), 16)}
			switch {
			case m.Kind == tuicore.MousePress && m.Button == tuicore.MouseLeft:
				p.Kind, p.Button = "press", "left"
			case m.Kind == tuicore.MouseWheel && m.Button == tuicore.WheelUp:
				p.Kind, p.Button = "wheel", "up"
			case m.Kind == tuicore.MouseWheel && m.Button == tuicore.WheelDown:
				p.Kind, p.Button = "wheel", "down"
			}
			if p.Kind != "" {
				// the gesture follows the run's protocol, the one the plugin was opened at and
				// answers by, never the panel's manifest (windowOf): a plugin opened at 12 is
				// promised its release or cancel, whatever its window was drawn from
				if p.Kind == "press" && r.e.m.Protocol >= 12 {
					v.endDrag() // one release or cancel per press: a press with one in hand ends it
				}
				r.send(plugin.MethodPointer, plugin.PointerParams(p))
				if p.Kind == "press" && r.e.m.Protocol >= 12 {
					v.dragRun, v.dragAt = r, tuicore.Point{X: m.X, Y: m.Y}
					if !v.Context().CapturePointer() {
						// refused: no motion or release will come, so the gesture ends at once. It is
						// defence: no golib refusal lets the press reach the view today (another node's
						// capture takes the press, and a trapping scope or a disabled policy drops it)
						v.dragRun = nil
						r.send(plugin.MethodPointer, plugin.PointerParams(v.gestureAt("release", v.dragAt)))
					}
				}
				return true
			}
		}
		return false
	}
	if r == nil {
		return false
	}
	if f, ok := ev.(tuicore.FocusEvent); ok {
		if f.Terminal {
			if !f.Gained {
				v.releaseKeys() // what is let go now is never told
			}
		} else if !r.e.m.Modal() && f.Gained != r.focused && !r.closing {
			r.focused = f.Gained
			v.syncKeys()
			r.send(plugin.MethodFocus, plugin.FocusParams(f.Gained))
		}
		return false
	}
	e, ok := ev.(tuicore.KeyEvent)
	if ok && v.keys.taking {
		if e.Kind != tuicore.KeyRelease && v.hostKey(e) {
			return false
		}
		v.takeKey(e)
		return true
	}
	if !ok || e.Kind == tuicore.KeyRelease {
		return false
	}
	// the protocol is the run's, the one the plugin was opened at: at 12 it is never sent F6 and
	// Shift+F6, which is its protocol's promise to it; what its window lists is the panel's (hostKey)
	if r.e.m.Protocol >= 12 && r.e.m.Card() && v.hostKey(e) {
		return false // the Window's Shortcut runs: F6 leaves the card, F11 maximizes its panel
	}
	if e.Code == tuicore.KeyEscape && e.Mods.Chord() == 0 {
		if !r.e.m.Modal() {
			return false // the panel's Drawer closes on it: the card hides, its plugin runs on
		}
		if r.e.m.Dialog.Esc == "hide" {
			r.hide()
		} else {
			r.close("")
		}
		return true
	}
	if k, ok := pluginKey(e); ok {
		r.send(plugin.MethodKey, plugin.KeyParams(k))
	}
	return true
}

// openMenu is a card's right-click menu, at a point in the card: Layout › (its panel's tiling, as
// every tileable panel's menu has it), then Close (Esc), which closes its panel as Esc does.
func (v *pluginView) openMenu(at tuicore.Point) bool {
	if v.menu == nil {
		v.menu = editor.NewEditorMenu(v, nil)
		v.menu.SetEnabled(true)
		v.menu.SetRows(v.menuRows)
	}
	return v.menu.OpenAt(at)
}

// menuRows are the card's right-click menu's rows, as it opens: Layout ›, then Close (Esc).
func (v *pluginView) menuRows() []widgetcore.MenuItemModel {
	var rows []widgetcore.MenuItemModel
	if v.pl != nil && v.card != "" {
		rows = layoutRows(v.pl.c, cardPanelID(v.card), coreRowOf)
	}
	return append(rows, menuCommand("plugin.card.close", "&Close (Esc)",
		editor.CoreMenuAction{ID: "plugin.card.close", Run: func(*editor.EditorCore) { v.closePanel() }}))
}

// closePanel closes the card's panel: the card hides, its plugin runs on.
func (v *pluginView) closePanel() {
	if v.pl == nil || v.card == "" {
		return
	}
	id := cardPanelID(v.card)
	if v.pl.c.PanelOpen(id) {
		v.pl.c.Keep(v.pl.c.View(id, "close"))
	}
}

// pluginKey is a key as the protocol names it.
func pluginKey(e tuicore.KeyEvent) (plugin.Key, bool) {
	k := plugin.Key{Ctrl: e.Mods&tuicore.ModCtrl != 0, Alt: e.Mods&tuicore.ModAlt != 0, Shift: e.Mods&tuicore.ModShift != 0}
	switch {
	case plugin.KeyName(e.Code) != "":
		k.Key = plugin.KeyName(e.Code)
	case e.Text != "":
		k.Key, k.Text = e.Text, e.Text
	case e.Code >= ' ' && e.Code < tuicore.KeyInsert && utf8.ValidRune(e.Code):
		k.Key = string(e.Code) // a chord, Ctrl+a: no text
	default:
		return plugin.Key{}, false
	}
	return k, true
}
