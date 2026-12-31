package app

import (
	"slices"
	"testing"

	"github.com/yongjohnlee80/autodoc/internal/sessionhost"
)

// TestEveryVerbWithARunTokenIsTheSessionsToo: a verb that carries a host's run token is one that a
// session's window asks its host for (sessionhost.CrewVerbs), or the host's own; and it begins as the
// host puts it together. One that is new and in neither would be refused in a session, and nowhere else.
func TestEveryVerbWithARunTokenIsTheSessionsToo(t *testing.T) {
	own := []string{"crew.claim", "crew.takeover", "crew.renew", "crew.release"}
	seen := map[string]bool{}
	for _, v := range Contracts("").Verbs {
		var names []string
		for _, p := range v.Params {
			names = append(names, p.Name)
		}
		if !slices.Contains(names, "run") {
			continue
		}
		seen[v.Verb] = true
		if slices.Contains(own, v.Verb) {
			continue
		}
		if !slices.Contains(sessionhost.CrewVerbs, v.Verb) {
			t.Errorf("%s carries a run token, and a session's window can't ask its host for it", v.Verb)
		}
		want := []string{"scope", "run", "epoch"}
		if sessionhost.NamesOther(v.Verb) {
			want = []string{"from", "to", "run", "epoch"}
		}
		if len(names) < len(want) || !slices.Equal(names[:len(want)], want) {
			t.Errorf("%s begins with %v, not %v", v.Verb, names, want)
		}
	}
	for _, v := range sessionhost.CrewVerbs {
		if !seen[v] {
			t.Errorf("%s is no verb that carries a run token", v)
		}
	}
}
