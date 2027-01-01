package featuretest

import "testing"

// TestAScriptedWindowHasNoSession: what waits for a session's question runs at once, and a project opens in
// this window, which has no session to leave and so doesn't ask whether it may.
func TestAScriptedWindowHasNoSession(t *testing.T) {
	var s ScriptedCore
	opened, here, asked := 0, 0, 0
	s.BeneathSession(func() { opened++ })
	if opened != 1 {
		t.Errorf("BeneathSession ran its dialog %d times before it returned, want once", opened)
	}
	s.ProjectSession("/a/project", func() bool { asked++; return true }, func() { here++ })
	if here != 1 || asked != 0 {
		t.Errorf("ProjectSession went on here %d times and asked %d times whether it still may, want once and never", here, asked)
	}
}
