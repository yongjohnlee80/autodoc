package relations

import (
	"flag"
	"os"
	"sync"

	"github.com/yongjohnlee80/autodoc/tui/feature/featuretest"
	tuicore "github.com/yongjohnlee80/golib/tui"
)

// update rewrites the goldens (testdata/) from what the views draw now.
var update = flag.Bool("update", false, "rewrite the goldens under testdata/")

// english is the host's English catalog (tui/qml/i18n), whose words the views read.
var english = sync.OnceValue(func() func(string) string { return featuretest.EnglishFrom(os.DirFS("../qml"), "i18n") })

// englishText is id's English, or id when the catalog has none.
func englishText(id string) string { return english()(id) }

// newScripted is a scripted Core in workspace ws answering in the host's English.
func newScripted(ws string) *featuretest.ScriptedCore {
	c := featuretest.NewScripted(ws)
	c.UseText(englishText)
	return c
}

// press is a key pressed: code, and the text it types.
func press(code rune, text string) tuicore.KeyEvent {
	return tuicore.KeyEvent{Kind: tuicore.KeyPress, Code: code, Text: text}
}
