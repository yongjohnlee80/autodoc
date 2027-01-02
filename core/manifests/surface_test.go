package manifests

import (
	"strings"
	"testing"
)

// [surface] is protocol 10's: refused below it and on a service, its context_menu host or plugin,
// host when unset.
func TestASurfaceNeedsProtocolTenAndSomethingToDrawIn(t *testing.T) {
	head := "name = \"pix\"\nkind = \"dialog\"\ncommand = [\"./pix\"]\n"
	for name, c := range map[string]struct {
		src, refusal string
	}{
		"protocol 9":      {head + "protocol = 9\n[surface]\n", "needs protocol = 10"},
		"a service":       {"name = \"pix\"\nkind = \"service\"\ncommand = [\"./pix\"]\nprotocol = 10\n[surface]\n", "a service has nothing to draw in"},
		"an unknown menu": {head + "protocol = 10\n[surface]\ncontext_menu = \"both\"\n", "want host or plugin"},
		"an unknown key":  {head + "protocol = 10\n[surface]\nvsync = true\n", "unknown key"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParsePlugin([]byte(c.src)); err == nil || !strings.Contains(err.Error(), c.refusal) {
				t.Errorf("err %v, want it refused: %s", err, c.refusal)
			}
		})
	}
	m, err := ParsePlugin([]byte(head + "protocol = 10\n[surface]\ntext_input = true\n"))
	if err != nil || m.Surface == nil || m.Surface.ContextMenu != "host" || !m.Surface.TextInput || m.Surface.AllKeys() {
		t.Fatalf("the positive control: %+v, %v", m.Surface, err)
	}
}

// [surface] keys is protocol 13's, and every key is a card's alone, without text input: a modal dialog that is
// sent Esc could not be closed. The question before an install says what such a card takes.
func TestEveryKeyIsACardsAtProtocolThirteen(t *testing.T) {
	head := "name = \"pix\"\nkind = \"dialog\"\ncommand = [\"./pix\"]\n"
	card := "[dialog]\nmodal = false\n"
	for name, c := range map[string]struct {
		src, refusal string
	}{
		"protocol 12":     {head + "protocol = 12\n" + card + "[surface]\nkeys = \"card\"\n", "needs protocol = 13"},
		"an unknown word": {head + "protocol = 13\n" + card + "[surface]\nkeys = \"some\"\n", "want card or all"},
		"a modal dialog":  {head + "protocol = 13\n[surface]\nkeys = \"all\"\n", "a card's alone"},
		"text input":      {head + "protocol = 13\n" + card + "[surface]\nkeys = \"all\"\ntext_input = true\n", "has no text_input"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParsePlugin([]byte(c.src)); err == nil || !strings.Contains(err.Error(), c.refusal) {
				t.Errorf("err %v, want it refused: %s", err, c.refusal)
			}
		})
	}
	const says = "takes every key while it is in front"
	for keys, want := range map[string]bool{"": false, "keys = \"card\"\n": false, "keys = \"all\"\n": true} {
		m, err := ParsePlugin([]byte(head + "protocol = 13\n" + card + "[surface]\n" + keys))
		if err != nil || m.Surface.AllKeys() != want {
			t.Fatalf("%q: every key %v, %v; want %v", keys, m.Surface.AllKeys(), err, want)
		}
		if got := strings.Contains(strings.Join(m.Declares(), "\n"), says); got != want {
			t.Errorf("%q: the install question says so: %v; want %v", keys, got, want)
		}
	}
	if (*Surface)(nil).AllKeys() {
		t.Error("a plugin with no surface has every key")
	}
}
