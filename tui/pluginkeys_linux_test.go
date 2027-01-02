//go:build linux

package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yongjohnlee80/autodoc/plugin"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	tuicore "github.com/yongjohnlee80/golib/tui"
)

// fakeRawKeys is a window's keyboard to a card with every key: what the card last made of it. The loop's.
type fakeRawKeys struct{ on bool }

func (k *fakeRawKeys) SetRawKeys(on bool) { k.on = on }

const allKeysCard = rightCard + "[surface]\ncontext_menu = \"plugin\"\nkeys = \"all\"\n"

// keyedCard is a card with every key, running with its keys, its surface painted at cols by rows cells' size:
// in a window when raw isn't nil. at is the card's first cell on the screen.
func keyedCard(t *testing.T, raw *fakeRawKeys) (r *running, run *pluginRun, logs string, at tuicore.Point) {
	t.Helper()
	withFakeSurfaces(t)
	dir := t.TempDir()
	installPluginAt(t, dir, "card", "dialog", "allkeys", allKeysCard, 13)
	_, r, logs = cardTUI(t, dir, nil)
	run = r.openPlugin("card")
	r.waitShown(t, "open ") // the card's first line
	at.X, at.Y = r.textAt("open ")
	onLoop(r, func() bool {
		if raw != nil {
			run.pl.keyboard = raw
		}
		run.surface.Resize(rigGeometry)
		return true
	})
	focusKeyedCard(t, r, run, logs)
	return r, run, logs, at
}

// focusKeyedCard gives run's card the keys once the stand-in's own write of the clipboard is dealt with. It
// writes it with its first surface, right after it says so (echo.Surface), and the write is refused, for the
// card hasn't the keys then. Given them before the write comes, it is a card with the user at it, whose write
// is rightly taken: the clipboard then holds a text that the tests here take for one that got past the guard.
func focusKeyedCard(t *testing.T, r *running, run *pluginRun, logs string) {
	t.Helper()
	waitSaid(t, logs, "card", "surface gen 1")
	r.waitWithin(t, "the pointer's shape, which the stand-in sends behind its write", daemonWait, func() bool {
		return onLoop(r, func() bool {
			run.mu.Lock()
			defer run.mu.Unlock()
			return run.pointer == pointerShapeOf("hand")
		})
	})
	if got := onLoop(r, func() string { return string(r.s.Backend.Clipboard()) }); got == fromThePlugin { // behind what the write posted
		t.Fatal("a card without the keys wrote the clipboard")
	}
	onLoop(r, func() bool { run.view.RequestFocus(); return true })
	waitSaid(t, logs, "card", "focus true")
}

// keysSaid waits for the plugin to have said n keys and pastes, and gives them without their mark.
func keysSaid(t *testing.T, logs string, n int) []string {
	t.Helper()
	out := waitSaidN(t, logs, "card", "k ", n)
	for i, s := range out {
		out[i] = strings.TrimPrefix(s, "k ")
	}
	return out
}

func wantKeys(t *testing.T, logs string, want ...string) {
	t.Helper()
	if got := keysSaid(t, logs, len(want)); !slices.Equal(got, want) {
		t.Fatalf("the plugin was sent\n  %q\nwant\n  %q", got, want)
	}
}

func down(code rune, mods tuicore.Mods) tuicore.Event {
	return tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: code, Mods: mods}
}

func up(code rune, mods tuicore.Mods) tuicore.Event {
	return tuicore.KeyEvent{Kind: tuicore.KeyRelease, Code: code, Mods: mods}
}

// In a window a card with every key is sent what the keyboard does: a modifier alone, Esc, which leaves any
// other card, a key held down as its repeats, and each release. The window's keyboard is raw meanwhile, and
// the plugin is told that releases come.
func TestACardWithEveryKeyIsSentWhatTheKeyboardDoes(t *testing.T) {
	t.Parallel()
	raw := &fakeRawKeys{}
	r, run, logs, _ := keyedCard(t, raw)
	waitSaid(t, logs, "card", "releases true")
	if !onLoop(r, func() bool { return raw.on }) {
		t.Fatal("the window's keys are not raw while the card has them")
	}
	r.keys(t,
		down(tuicore.KeyLeftControl, tuicore.ModCtrl), down('c', tuicore.ModCtrl), up('c', tuicore.ModCtrl), up(tuicore.KeyLeftControl, 0),
		down(tuicore.KeyLeftSuper, tuicore.ModSuper), up(tuicore.KeyLeftSuper, 0),
		down(tuicore.KeyEscape, 0), up(tuicore.KeyEscape, 0),
		down('a', 0), down('a', 0), up('a', 0))
	wantKeys(t, logs, "C-Ctrl press", "C-c press", "C-c release", "C-Ctrl release", "W-Super press", "W-Super release",
		"Esc press", "Esc release", "a press", "a repeat", "a release")
	if onLoop(r, func() bool { return run.hidden }) {
		t.Fatal("Esc closed a card that is sent every key")
	}
}

// A key the window names by its symbol is another key by its release when Shift went first: its release is told
// for the press that was.
func TestAKeyThatChangedItsSymbolIsReleased(t *testing.T) {
	t.Parallel()
	r, _, logs, _ := keyedCard(t, &fakeRawKeys{})
	r.keys(t, down(tuicore.KeyLeftShift, tuicore.ModShift), down('!', tuicore.ModShift), up(tuicore.KeyLeftShift, 0), up('1', 0), down('b', 0), up('b', 0))
	wantKeys(t, logs, "S-Shift press", "S-! press", "S-Shift release", "S-! release", "b press", "b release")
}

// F6 leaves the card: what is down is released, keys and the pointer's button, before the plugin is told that
// the keys have gone, and the window's keyboard is as it was.
func TestLeavingACardWithEveryKeyReleasesWhatIsDown(t *testing.T) {
	t.Parallel()
	raw := &fakeRawKeys{}
	r, _, logs, at := keyedCard(t, raw)
	r.keys(t, tuicore.MouseEvent{Kind: tuicore.MousePress, Button: tuicore.MouseLeft, X: at.X + 2, Y: at.Y + 1, Count: 1},
		down(tuicore.KeyLeftShift, tuicore.ModShift), down('x', tuicore.ModShift), down(tuicore.KeyF6, 0))
	waitSaid(t, logs, "card", "focus false")
	wantKeys(t, logs, "S-Shift press", "S-x press", "S-x release", "S-Shift release")
	all := said(t, logs, "card")
	left, button := slices.Index(all, "focus false"), slices.IndexFunc(all, func(s string) bool { return strings.HasPrefix(s, "p release left") })
	if button < 0 || button > left {
		t.Fatalf("the pointer's button was not released before the keys went: %q", all)
	}
	if onLoop(r, func() bool { return raw.on }) {
		t.Fatal("the window's keys are still raw after the card lost them")
	}
}

// A card that is closed has what is down released too, ahead of its end, and so has one that is open as AutoDoc
// quits. A paste that waits is given up, and its answer does nothing.
func TestClosingACardWithEveryKeyReleasesWhatIsDown(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(*pluginRun){
		"its close control": func(run *pluginRun) { run.stopFor(plugin.CloseOff, "") },
		"AutoDoc quits":     func(run *pluginRun) { run.pl.stopPlugins() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, run, logs, at := keyedCard(t, &fakeRawKeys{})
			r.keys(t, tuicore.MouseEvent{Kind: tuicore.MousePress, Button: tuicore.MouseLeft, X: at.X, Y: at.Y, Count: 1},
				down(tuicore.KeyLeftControl, tuicore.ModCtrl), down('v', tuicore.ModCtrl))
			waitReads(t, r, 1)
			r.keys(t, down('a', 0))
			onLoop(r, func() bool { stop(run); return true })
			<-run.shutDone
			wantKeys(t, logs, "C-Ctrl press", "C-Ctrl release")
			if got := waitSaidN(t, logs, "card", "p ", 2); !strings.HasPrefix(got[1], "p release left") {
				t.Errorf("the button was told as %q", got)
			}
			r.s.Backend.AnswerClipboard("too late", nil)
			wantKeys(t, logs, "C-Ctrl press", "C-Ctrl release")
		})
	}
}

// A plugin that no longer reads as the user closes its card is closed once, and not told of as a failure.
func TestClosingACardThatTakesNoMoreEndsItOnce(t *testing.T) {
	t.Parallel()
	r, run, logs, at := keyedCard(t, &fakeRawKeys{})
	r.keys(t, tuicore.MouseEvent{Kind: tuicore.MousePress, Button: tuicore.MouseLeft, X: at.X, Y: at.Y, Count: 1},
		down(tuicore.KeyLeftControl, tuicore.ModCtrl), down('a', tuicore.ModCtrl))
	keysSaid(t, logs, 2)
	onLoop(r, func() bool { run.out.close(); run.stopFor(plugin.CloseOff, ""); return true }) // it takes no more
	<-run.shutDone
	for _, n := range onLoop(r, func() []feature.Notice { return slices.Clone(r.h.noticeLog.Items) }) {
		if strings.Contains(n.Text, "not reading") {
			t.Errorf("the user closed it, and was told %q", n.Text)
		}
	}
}

// When the whole window loses the keyboard, a key that is down is released: it may be let go elsewhere.
func TestAWindowThatLosesTheKeyboardReleasesACardsKeys(t *testing.T) {
	t.Parallel()
	r, _, logs, _ := keyedCard(t, &fakeRawKeys{})
	r.keys(t, down('x', 0), tuicore.FocusEvent{Terminal: true}, tuicore.FocusEvent{Terminal: true, Gained: true}, down('y', 0), up('y', 0))
	wantKeys(t, logs, "x press", "x release", "y press", "y release")
}

// The other machine's text reaches the clipboard only while the user is at the picture: not before the card has
// the keys, nor while another window has the keyboard.
func TestACardWithEveryKeyWritesTheClipboardOnlyWhileTheUserIsThere(t *testing.T) {
	t.Parallel()
	r, run, logs, _ := keyedCard(t, &fakeRawKeys{})
	wrote, was := 0, string(r.s.Backend.Clipboard())
	if was != "" { // it wrote with its first surface, before it had the keys
		t.Fatalf("a card without the keys wrote the clipboard: %q", was)
	}
	write := func(when string, want bool) {
		t.Helper()
		wrote++
		r.keys(t, down('w', 0), up('w', 0))
		waitSaidN(t, logs, "card", "wrote", wrote)
		r.keys(t, down(tuicore.KeyLeftShift, 0), up(tuicore.KeyLeftShift, 0)) // the write was asked before these are said
		waitSaidN(t, logs, "card", "k Shift release", wrote)
		now := onLoop(r, func() string { return string(r.s.Backend.Clipboard()) })
		if (now != was) != want {
			t.Errorf("%s: the clipboard was written: %v; want %v", when, now != was, want)
		}
		was = now
	}
	write("at the picture", true)
	r.keys(t, tuicore.FocusEvent{Terminal: true})
	write("another window in front", false)
	r.keys(t, tuicore.FocusEvent{Terminal: true, Gained: true})
	write("back again", true)
	r.keys(t, tuicore.FocusEvent{Terminal: true})
	onLoop(r, func() bool { return r.h.p.Call("editor", "forceActiveFocus") == nil }) // as a dialog over the card does, or an agent's command
	waitSaid(t, logs, "card", "focus false")
	onLoop(r, func() bool { run.view.RequestFocus(); return true })
	waitSaidN(t, logs, "card", "focus true", 2)
	write("the keys left the card and came back, with another window in front", false)
}

// What a run asked is not carried out once it was stopped, nor in the name of the run that has its card by then.
func TestAStoppedRunDoesNotWriteTheClipboard(t *testing.T) {
	t.Parallel()
	r, old, logs, _ := keyedCard(t, &fakeRawKeys{})
	late := func() string {
		onLoop(r, func() bool {
			old.onNote(plugin.MethodClipboardWrite, plugin.ClipboardWriteParams("stale"))
			return true
		})
		return onLoop(r, func() string { return string(r.s.Backend.Clipboard()) }) // behind what onNote posted
	}
	onLoop(r, func() bool { old.stopFor(plugin.CloseOff, ""); return true })
	if got := late(); got != "" {
		t.Errorf("a stopped run wrote the clipboard: %q", got)
	}
	<-old.shutDone
	run := r.openPlugin("card") // its log begins anew
	waitSaid(t, logs, "card", "open ")
	onLoop(r, func() bool { run.pl.keyboard = &fakeRawKeys{}; run.surface.Resize(rigGeometry); return true })
	focusKeyedCard(t, r, run, logs)
	was := onLoop(r, func() string { return string(r.s.Backend.Clipboard()) })
	if run == old || !onLoop(r, func() bool { return run.view == old.view && run.view.mayWriteClipboard(run) }) {
		t.Fatal("the card's next run is not at the same card, with its keys")
	}
	if got := late(); got != was {
		t.Errorf("a run wrote the clipboard in the name of the one after it: %q", got)
	}
}

// A drag keeps the pointer: its motion and its release reach the card from off it.
func TestACardWithEveryKeyKeepsThePointerWhileAButtonIsDown(t *testing.T) {
	t.Parallel()
	r, _, logs, at := keyedCard(t, &fakeRawKeys{})
	r.keys(t, tuicore.MouseEvent{Kind: tuicore.MousePress, Button: tuicore.MouseLeft, X: at.X, Y: at.Y, Count: 1},
		tuicore.MouseEvent{Kind: tuicore.MouseMotion, X: at.X - 3, Y: at.Y},
		tuicore.MouseEvent{Kind: tuicore.MouseRelease, Button: tuicore.MouseLeft, X: at.X - 3, Y: at.Y})
	got := waitSaidN(t, logs, "card", "p ", 3) // each at the middle of its cell, of 10 by 20
	if want := []string{"p press left 5,10", "p move  -25,10", "p release left -25,10"}; !slices.Equal(got, want) {
		t.Fatalf("the plugin was sent %q; want %q", got, want)
	}
	r.keys(t, tuicore.MouseEvent{Kind: tuicore.MouseMotion, X: at.X - 4, Y: at.Y}, down('z', 0))
	keysSaid(t, logs, 1)
	if got := saidLines(t, logs, "card", "p "); len(got) != 3 {
		t.Fatalf("the card still has the pointer after the release: %q", got)
	}
}

// A paste chord goes with the clipboard's text, in its place: what is typed behind it, and what is let go,
// waits for it.
func TestAPasteKeepsItsPlaceAmongTheKeys(t *testing.T) {
	t.Parallel()
	r, _, logs, _ := keyedCard(t, &fakeRawKeys{})
	r.keys(t, down(tuicore.KeyLeftControl, tuicore.ModCtrl), down('v', tuicore.ModCtrl))
	waitReads(t, r, 1)
	r.keys(t, up('v', tuicore.ModCtrl), up(tuicore.KeyLeftControl, 0), down('a', 0), up('a', 0))
	if got := saidLines(t, logs, "card", "k "); len(got) > 1 {
		t.Fatalf("before the clipboard answered the plugin was sent %q", got)
	}
	r.s.Backend.AnswerClipboard("some text", nil)
	wantKeys(t, logs, "C-Ctrl press", `paste "some text" with v press ctrl=true`, "C-v release", "C-Ctrl release", "a press", "a release")
}

// A paste the clipboard fails is dropped whole, its release too: sent as a bare chord it would paste something
// older over there. The keys behind it go on, and its late release is not taken for theirs.
func TestAPasteTheClipboardFailsIsDropped(t *testing.T) {
	t.Parallel()
	r, _, logs, _ := keyedCard(t, &fakeRawKeys{})
	r.keys(t, down('v', tuicore.ModCtrl))
	waitReads(t, r, 1)
	r.keys(t, down('a', 0), up('v', 0), down('a', 0), up('a', 0))
	r.s.Backend.AnswerClipboard("", errors.New("it was taken away"))
	wantKeys(t, logs, "a press", "a repeat", "a release")
	r.waitShown(t, "nothing was pasted")
	r.keys(t, down('v', tuicore.ModCtrl)) // and the next one is a paste again
	waitReads(t, r, 1)
	r.s.Backend.AnswerClipboard("now", nil)
	wantKeys(t, logs, "a press", "a repeat", "a release", `paste "now" with v press ctrl=true`)
}

// More keys behind a paste than wait give it up. None of them is lost: a release among them would leave its key
// down over there.
func TestAPasteThatTooManyKeysFollowIsDropped(t *testing.T) {
	t.Parallel()
	r, run, logs, _ := keyedCard(t, &fakeRawKeys{})
	want := []string{"C-Ctrl press"}
	// all in one turn of the loop, as the clipboard's own time would run out between them on a busy machine
	waiting, given := 0, false
	onLoop(r, func() bool {
		v := run.view
		press := func(es ...tuicore.Event) {
			for _, e := range es {
				v.takeKey(e.(tuicore.KeyEvent))
			}
		}
		press(down(tuicore.KeyLeftControl, tuicore.ModCtrl), down('v', tuicore.ModCtrl))
		for range maxHeldKeys / 2 {
			press(down('a', 0), up('a', 0))
			want = append(want, "a press", "a release")
		}
		if p := v.keys.paste; p != nil {
			waiting = len(p.held)
		}
		press(up(tuicore.KeyLeftControl, 0))
		given = v.keys.paste == nil
		press(up('v', 0), down('b', 0), up('b', 0))
		return true
	})
	if waiting != maxHeldKeys || !given {
		t.Fatalf("%d keys waited behind the paste, and one more gave it up: %v; want %d, true", waiting, given, maxHeldKeys)
	}
	want = append(want, "C-Ctrl release", "b press", "b release")
	wantKeys(t, logs, want...)
	r.waitNotice(t, "too many keys were pressed before the clipboard answered")
	r.s.Backend.AnswerClipboard("too late", nil)
	r.keys(t, down('c', 0), up('c', 0))
	wantKeys(t, logs, append(want, "c press", "c release")...)
}

// Text longer than one message to a plugin is not pasted, and the user is told: sent, it would end the plugin.
func TestAPasteLongerThanAMessageIsNotSent(t *testing.T) {
	t.Parallel()
	r, _, logs, _ := keyedCard(t, &fakeRawKeys{})
	long := strings.Repeat("x", plugin.MaxMessageBytes)
	r.keys(t, down('v', tuicore.ModCtrl))
	waitReads(t, r, 1)
	r.s.Backend.AnswerClipboard(long, nil)
	r.waitShown(t, "longer than 1 MiB")
	r.keys(t, down('a', 0), up('v', 0), down('a', 0), up('a', 0), tuicore.PasteEvent{Text: long}, down('b', 0), up('b', 0))
	wantKeys(t, logs, "a press", "a repeat", "a release", "b press", "b release")
}

// A paste that waits as the keys leave is given up, with what was typed behind it: its answer does nothing,
// nor to the card that has the keys again.
func TestAPasteLeftBehindDoesNothing(t *testing.T) {
	t.Parallel()
	r, run, logs, _ := keyedCard(t, &fakeRawKeys{})
	r.keys(t, down('v', tuicore.ModCtrl))
	waitReads(t, r, 1)
	r.keys(t, down('a', 0), down(tuicore.KeyF6, 0))
	waitSaid(t, logs, "card", "focus false")
	onLoop(r, func() bool { run.view.RequestFocus(); return true })
	waitSaidN(t, logs, "card", "focus true", 2)
	r.s.Backend.AnswerClipboard("too late", nil)
	r.keys(t, down('b', 0), up('b', 0))
	wantKeys(t, logs, "b press", "b release")
}

// In a terminal a key comes without its release, so each press brings its own, and the plugin is told that
// none is to be waited for. Where its clipboard can't be read, Ctrl+V is a key.
func TestInATerminalEachPressBringsItsRelease(t *testing.T) {
	t.Parallel()
	r, _, logs, _ := keyedCard(t, nil)
	waitSaid(t, logs, "card", "releases false")
	r.keys(t, key('a'), esc(), up(tuicore.KeyEscape, 0), down('v', tuicore.ModCtrl))
	waitReads(t, r, 1)
	r.s.Backend.AnswerClipboard("text", nil)
	r.keys(t, tuicore.PasteEvent{Text: "the terminal's own"})
	waitSaid(t, logs, "card", "paste the terminal's own")
	wantKeys(t, logs, "a press", "a release", "Esc press", "Esc release", `paste "text" with v press ctrl=true`, "C-v release")
}

// waitReads waits until n reads of the clipboard are held.
func waitReads(t *testing.T, r *running, n int) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); r.s.Backend.ClipboardReads() != n; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d reads of the clipboard are held; want %d", r.s.Backend.ClipboardReads(), n)
		}
	}
}

// Asked for its cells, a card is a card of cells: its keys are plain presses, Esc hides it, and the window's
// keyboard is as it was. Asked for its pixels again it has every key again, and the surface is the same one.
func TestACardShowsItsCellsAndItsPixelsInTurn(t *testing.T) {
	t.Parallel()
	raw := &fakeRawKeys{}
	r, run, logs, at := keyedCard(t, raw)
	r.keys(t, down(tuicore.KeyLeftShift, tuicore.ModShift), down('f', 0)) // f shows the cells
	wantKeys(t, logs, "S-Shift press", "f press", "f release", "S-Shift release")
	if got := onLoop(r, func() [2]bool { return [2]bool{raw.on, run.view.surfaceMode()} }); got != [2]bool{} {
		t.Fatalf("with its cells shown: raw keys %v, pixels %v; want neither", got[0], got[1])
	}
	r.keys(t, tuicore.MouseEvent{Kind: tuicore.MousePress, Button: tuicore.MouseLeft, X: at.X + 1, Y: at.Y, Count: 1},
		tuicore.MouseEvent{Kind: tuicore.MouseRelease, Button: tuicore.MouseLeft, X: at.X + 1, Y: at.Y}, tuicore.PasteEvent{Text: "into a field"},
		key('g'), key('p')) // p the pixels
	waitSaid(t, logs, "card", "pointer press left 1,0 x1")
	waitSaid(t, logs, "card", "paste into a field")
	wantKeys(t, logs, "S-Shift press", "f press", "f release", "S-Shift release", "g", "p")
	for deadline := time.Now().Add(20 * time.Second); !onLoop(r, func() bool { return raw.on }); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("with its pixels shown again the card was not given every key")
		}
	}
	r.keys(t, down('h', 0), up('h', 0), down('f', 0))
	wantKeys(t, logs, "S-Shift press", "f press", "f release", "S-Shift release", "g", "p", "h press", "h release", "f press", "f release")
	if got := saidLines(t, logs, "card", "surface gen"); len(got) != 1 {
		t.Fatalf("showing the pixels again made generations %q; want the one there was", got)
	}
	r.keys(t, esc())
	waitSaid(t, logs, "card", "hide")
}

// In a terminal the picture goes as the cells show, a frame sent meanwhile is answered not_shown and never
// comes over them, and the picture is back with the pixels. A size the card takes meanwhile is told at once.
func TestATerminalTakesThePictureAwayWhileTheCellsShow(t *testing.T) {
	dir := t.TempDir()
	installPluginAt(t, dir, "card", "dialog", "allkeys", allKeysCard, 13)
	_, r, logs := cardTUI(t, dir, nil)
	onLoop(r, func() bool { r.h.graphicsOverride = func() tuicore.Tri { return tuicore.TriYes }; return true })
	run := r.openPlugin("card")
	waitSaid(t, logs, "card", "frame.done drawn")
	onLoop(r, func() bool { run.view.RequestFocus(); return true })
	waitSaid(t, logs, "card", "focus true")
	waitImages(t, r, "the first frame", 1)
	r.keys(t, key('f'))
	waitImages(t, r, "the cells shown", 0)
	r.waitShown(t, "k f release") // the card's own cells
	r.s.Backend.InjectResize(120, 40)
	waitSaid(t, logs, "card", "surface gen 2")
	waitSaid(t, logs, "card", "frame.done not_shown") // the frame of the new size
	if got := r.s.Backend.Images(); len(got) != 0 {
		t.Fatalf("a frame sent while the cells show put %d pictures over them", len(got))
	}
	r.keys(t, key('p'))
	waitImages(t, r, "the pixels shown again", 1)
}
