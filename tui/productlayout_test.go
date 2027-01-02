package tui

import (
	"bytes"
	"strings"
	"testing"
	"testing/fstest"

	tuidecl "github.com/yongjohnlee80/golib/tui/decl"
)

// standInText is a program's own text, in two languages.
func standInText(ko string) fstest.MapFS {
	file := func(lang, text string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte(`<?xml version="1.0" encoding="utf-8"?>
<TS version="2.1" language="` + lang + `"><context><name>standin</name>
<message id="standin.project"><source>Project here</source><translation>` + text + `</translation></message>
</context></TS>`)}
	}
	return fstest.MapFS{standInName + "_en.xml": file("en", "Project here"), standInName + "_ko_KR.xml": file("ko_KR", ko)}
}

// TestAProgramAddsToAutoDocsLayout: another program's layout is AutoDoc's with a menu of its own, its
// title in the program's own text, in the language of the UI, AutoDoc's own text beside it as it was.
func TestAProgramAddsToAutoDocsLayout(t *testing.T) {
	const at = "        Menu {\n            title: qsTrId(\"autodoc.main.go\")\n"
	own := MainQML(false)
	if n := bytes.Count(own, []byte(at)); n != 1 {
		t.Fatalf("the Go menu is in AutoDoc's layout %d times", n)
	}
	src := bytes.Replace(own, []byte(at), []byte("        Menu { title: qsTrId(\"standin.project\"); MenuItem { text: \"x\" } }\n"+at), 1)
	p := standInProduct(t)
	p.Translations = standInText("여기 프로젝트")
	o := productOptions(Options{Layout: src}, p)
	r := runTUI(t, NewSession("unused", nil), o)
	onLoop(r, func() bool {
		if r.h.menuAutoHide(r.h.prefs) {
			r.h.toggleMenuBar()
		}
		return true
	})
	r.s.WaitForText(t, "Project here")
	onLoop(r, func() bool { r.h.setLanguage("ko_KR"); return true })
	r.s.WaitForText(t, "여기 프로젝트")
	if got := onLoop(r, func() [2]string { return [2]string{r.h.tr("standin.project"), r.h.tr("autodoc.main.explorer")} }); got[0] != "여기 프로젝트" || got[1] == "" || strings.Contains(got[1], "autodoc.main") {
		t.Errorf("in Korean the program's text is %q and AutoDoc's %q", got[0], got[1])
	}
}

// TestAProgramsKeysAreInTheUIsLanguage: a program's own key is on SPC's card in the language of the UI, by the
// program's catalogs; one that they don't hold, or hold otherwise, as it is written.
func TestAProgramsKeysAreInTheUIsLanguage(t *testing.T) {
	p := standInProduct(t)
	text := func(lang, known, other string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte(`<?xml version="1.0" encoding="utf-8"?>
<TS version="2.1" language="` + lang + `"><context><name>standin</name>
<message id="autodoc.key.open_a_thing"><source>open a thing</source><translation>` + known + `</translation></message>
<message id="autodoc.key.another_thing"><source>another</source><translation>` + other + `</translation></message>
</context></TS>`)}
	}
	p.Translations = fstest.MapFS{standInName + "_en.xml": text("en", "open a thing", "another"), standInName + "_ko_KR.xml": text("ko_KR", "무엇 열기", "다른 것")}
	h := newHost(NewSession("unused", nil), productOptions(Options{}, p)) // no program yet
	t.Cleanup(h.cancel)
	if got := h.trOr("autodoc.key.open_a_thing", "open a thing"); got != "open a thing" {
		t.Errorf("before the program there is, the key is %q", got)
	}
	r := runTUI(t, NewSession("unused", nil), productOptions(Options{}, p))
	for lang, want := range map[string][3]string{"en": {"open a thing", "another thing", "recent files"}, "ko_KR": {"무엇 열기", "another thing", "최근 파일"}} {
		onLoop(r, func() bool { r.h.setLanguage(lang); return true })
		got := onLoop(r, func() (out [3]string) {
			for i, does := range []string{"open a thing", "another thing", "recent files"} {
				out[i] = r.h.keys.Text("autodoc.key.", does)
			}
			return out
		})
		if got != want {
			t.Errorf("in %s the keys are %q, want %q", lang, got, want)
		}
	}
}

// TestMainQMLIsWhatAutoDocStartsWith: with no layout given the program starts on MainQML, a window in
// its own theme; and what a caller does to the bytes is not done to AutoDoc's.
func TestMainQMLIsWhatAutoDocStartsWith(t *testing.T) {
	for window, theme := range map[bool]string{false: "dark", true: defaultGUITheme} {
		got := MainQML(window)
		if th := themeOf(got); th != theme {
			t.Errorf("window %v: the theme is %q, want %q", window, th, theme)
		}
		h := newHost(NewSession("unused", nil), Options{GUI: window})
		t.Cleanup(h.cancel)
		_ = h.options(Options{GUI: window})
		if want := h.plugins.withCardPanels(h.windowLayout(got)); !bytes.Equal(h.layoutSrc, want) {
			t.Errorf("window %v: AutoDoc starts on another layout", window)
		}
		clear(got)
		if again := MainQML(window); themeOf(again) != theme {
			t.Errorf("window %v: a caller's change reached AutoDoc's own layout", window)
		}
	}
}

// TestAProgramsBrokenTextIsAnError: a catalog that does not load stops the program, by the file's name.
func TestAProgramsBrokenTextIsAnError(t *testing.T) {
	p := standInProduct(t)
	p.Translations = fstest.MapFS{standInName + "_ko_KR.xml": {Data: []byte("<TS")}}
	o := productOptions(Options{}, p)
	h := newHost(NewSession("unused", nil), o)
	t.Cleanup(h.cancel)
	if _, err := tuidecl.NewProgram(h.options(o)...); err == nil || !strings.Contains(err.Error(), standInName+"_ko_KR.xml") {
		t.Errorf("a broken catalog: %v", err)
	}
}

// TestAProgramsAboutNamesNoLog: About names the daemon's log where there is one to name, and has no
// line for it where there is none, in either of its two forms.
func TestAProgramsAboutNamesNoLog(t *testing.T) {
	for log, line := range map[string]string{"": "", "/state/serve.log": "(log: /state/serve.log)"} {
		h := newHost(NewSession("unused", nil), Options{AboutInfo: AboutInfo{Version: "v1", Config: "/cfg", Log: log}})
		t.Cleanup(h.cancel)
		if text := h.aboutText(); strings.Contains(text, "(log:") != (log != "") || !strings.Contains(text, line) || !strings.Contains(text, "/cfg\n") {
			t.Errorf("with the log %q, About is:\n%s", log, text)
		}
		if got := h.aboutState()["App.aboutLog"]; got != line {
			t.Errorf("with the log %q, its line is %q, want %q", log, got, line)
		}
	}
}
