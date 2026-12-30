package rpc

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	"github.com/yongjohnlee80/autodoc/core/store"
)

// grantsRig is a daemon whose preferences, grants and event log are a store of the test's own.
func grantsRig(t *testing.T) (*rig, *store.Store) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "grants.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() }) // after the server has stopped: cleanups run last first
	return serveWith(t, WithPreferences(db), WithEvents(db)), db
}

// grantsOf reads a grants verb's answer as a client decodes it: the count, and holder → capabilities.
func grantsOf(t *testing.T, res any) (int64, map[string][]string) {
	t.Helper()
	m, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("a grants answer is %T (%v), want a map", res, res)
	}
	rev, ok := m["rev"].(int64)
	if !ok {
		t.Fatalf("rev is %T (%v), want an integer", m["rev"], m["rev"])
	}
	hs, ok := m["holders"].(map[string]any)
	if !ok {
		t.Fatalf("holders is %T (%v), want a map, never null", m["holders"], m["holders"])
	}
	out := map[string][]string{}
	for h, caps := range hs {
		cm, ok := caps.(map[string]any)
		if !ok {
			t.Fatalf("holder %q has %T, want a map of capabilities", h, caps)
		}
		out[h] = []string{}
		for c, on := range cm {
			if on != true {
				t.Errorf("capability %q of %q is %v, want true", c, h, on)
			}
			out[h] = append(out[h], c)
		}
		sortStrings(out[h])
	}
	return rev, out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// A session that said hello as a program of its own reads and changes that program's grants, and
// no other's: no param names a program.
func TestAProgramReadsAndChangesItsOwnGrantsAndNoOthers(t *testing.T) {
	r, db := grantsRig(t)
	ctx := context.Background()
	one, _, err := helloAs(r, Protocol, "standin")
	if err != nil {
		t.Fatal(err)
	}
	rev, hs := grantsOf(t, call(t, one, "grants.list"))
	if rev != 0 || len(hs) != 0 {
		t.Errorf("a program with no grants reads rev %d, %v; want 0 and none", rev, hs)
	}
	rev, hs = grantsOf(t, call(t, one, "grants.set", "plugin:notes", []any{"fs.read", "net"}, true))
	if rev != 1 || !reflect.DeepEqual(hs, map[string][]string{"plugin:notes": {"fs.read", "net"}}) {
		t.Errorf("the first grant answers rev %d, %v", rev, hs)
	}
	other, _, err := helloAs(r, Protocol, "another")
	if err != nil {
		t.Fatal(err)
	}
	rev, hs = grantsOf(t, call(t, other, "grants.list"))
	if rev != 0 || len(hs) != 0 {
		t.Errorf("another program reads rev %d, %v; want its own: 0 and none", rev, hs)
	}
	rev, hs = grantsOf(t, call(t, other, "grants.set", "plugin:notes", []any{"exec"}, true))
	if rev != 1 || !reflect.DeepEqual(hs, map[string][]string{"plugin:notes": {"exec"}}) {
		t.Errorf("another program's first grant answers rev %d, %v; want its own alone", rev, hs)
	}
	rev, hs = grantsOf(t, call(t, one, "grants.set", "plugin:notes", []any{"net"}, false))
	if rev != 2 || !reflect.DeepEqual(hs, map[string][]string{"plugin:notes": {"fs.read"}}) {
		t.Errorf("a revoke in the first answers rev %d, %v", rev, hs)
	}
	// a second session of the same program reads what the first wrote
	again, _, err := helloAs(r, Protocol, "standin")
	if err != nil {
		t.Fatal(err)
	}
	rev, hs = grantsOf(t, call(t, again, "grants.list"))
	if rev != 2 || !reflect.DeepEqual(hs, map[string][]string{"plugin:notes": {"fs.read"}}) {
		t.Errorf("a second session of the program reads rev %d, %v; want what the first left", rev, hs)
	}
	// and the store has each under its own name
	for name, want := range map[string]store.Grants{
		"standin": {Rev: 2, Holders: map[string]map[string]bool{"plugin:notes": {"fs.read": true}}},
		"another": {Rev: 1, Holders: map[string]map[string]bool{"plugin:notes": {"exec": true}}},
	} {
		if got, err := db.Grants(ctx, name); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("the store's grants of %q = %+v, %v; want %+v", name, got, err, want)
		}
	}
}

// AutoDoc's own sessions, a session with no name and one whose name is past a product's bound have
// no grants of their own: both verbs answer "unsupported", and nothing is read or written for them.
func TestAutoDocsOwnSessionsAndNamelessOnesHaveNoGrants(t *testing.T) {
	r, db := grantsRig(t)
	ctx := context.Background()
	long := strings.Repeat("n", store.MaxGrantProduct+1)
	sessions := map[string]*golibrpc.Client{}
	for _, name := range []string{TUIName, CLIName, "autodoc-restart", "autodoc", long, "stand\x00in", "stand\xffin"} {
		cli, _, err := helloAs(r, Protocol, name)
		if err != nil {
			t.Fatalf("hello as %q: %v", name, err)
		}
		sessions[name] = cli
	}
	nameless := r.dial(false)
	if _, err := nameless.Call(ctx, "sys.hello", map[string]any{"protocol": Protocol}); err != nil {
		t.Fatal(err)
	}
	sessions[""] = nameless
	for name, cli := range sessions {
		shown := name
		if len(shown) > 20 {
			shown = shown[:20] + "…"
		}
		if _, err := cli.Call(ctx, "grants.list"); code(err) != CodeUnsupported {
			t.Errorf("grants.list as %q = %v; want unsupported (%d)", shown, err, CodeUnsupported)
		}
		for _, on := range []bool{true, false} {
			if _, err := cli.Call(ctx, "grants.set", "plugin:notes", []any{"net"}, on); code(err) != CodeUnsupported {
				t.Errorf("grants.set (on=%v) as %q = %v; want unsupported (%d)", on, shown, err, CodeUnsupported)
			}
		}
		if name == "" {
			continue
		}
		if !utf8.ValidString(name) {
			continue // nothing could be kept under it on both engines, so nothing is asked
		}
		if g, err := db.Grants(ctx, name); err != nil || g.Rev != 0 || len(g.Holders) != 0 {
			t.Errorf("the store's grants under %q afterwards = %+v, %v; want none and no count", shown, g, err)
		}
	}
	evs, _, _, err := db.Events(ctx, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Kind == "grants.changed" {
			t.Errorf("a refused change logged %+v", e)
		}
	}
}

// A server given nothing that keeps grants answers a program's session "unsupported" too.
func TestAServerWithNoGrantsAnswersUnsupported(t *testing.T) {
	r := serve(t)
	cli, _, err := helloAs(r, Protocol, "standin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Call(context.Background(), "grants.list"); code(err) != CodeUnsupported {
		t.Errorf("grants.list on a server with no grants = %v; want unsupported", err)
	}
	if _, err := cli.Call(context.Background(), "grants.set", "plugin:notes", []any{"net"}, true); code(err) != CodeUnsupported {
		t.Errorf("grants.set on a server with no grants = %v; want unsupported", err)
	}
}

// A session below the protocol that brought the verbs does not know them: an unknown method that
// names the protocol, as for any verb above a session's own.
func TestASessionBelowTheGrantsProtocolDoesNotKnowTheVerbs(t *testing.T) {
	r, db := grantsRig(t)
	cli, _, err := helloAs(r, 55, "standin")
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"grants.list", "grants.set"} {
		params := []any{}
		if verb == "grants.set" {
			params = []any{"plugin:notes", []any{"net"}, true}
		}
		_, err := cli.Call(context.Background(), verb, params...)
		var re *golibrpc.Error
		if !errors.As(err, &re) || re.Code != golibrpc.CodeMethodNotFound || !strings.Contains(re.Message, "needs protocol 56") {
			t.Errorf("%s at protocol 55 = %v; want an unknown method naming protocol 56", verb, err)
		}
	}
	if g, err := db.Grants(context.Background(), "standin"); err != nil || g.Rev != 0 || len(g.Holders) != 0 {
		t.Errorf("after the calls of a session below the protocol the store has %+v, %v; want nothing", g, err)
	}
}

// A change past a bound answers invalid params over the wire, never an internal error, and writes
// nothing.
func TestAGrantPastABoundAnswersInvalidParams(t *testing.T) {
	r, db := grantsRig(t)
	ctx := context.Background()
	cli, _, err := helloAs(r, Protocol, "standin")
	if err != nil {
		t.Fatal(err)
	}
	call(t, cli, "grants.set", "plugin:notes", []any{"fs.read"}, true)
	many := make([]any, store.MaxGrantChange+1)
	for i := range many {
		many[i] = "c" + strings.Repeat("x", i)
	}
	for name, params := range map[string][]any{
		"no holder":                         {"", []any{"net"}, true},
		"a holder past its bound":           {strings.Repeat("h", store.MaxGrantHolder+1), []any{"net"}, true},
		"no capability":                     {"plugin:notes", []any{}, true},
		"an empty capability among others":  {"plugin:notes", []any{"net", ""}, true},
		"a capability past its bound":       {"plugin:notes", []any{strings.Repeat("c", store.MaxGrantCapability+1)}, false},
		"more capabilities than a call has": {"plugin:notes", many, true},
		"a holder with a NUL":               {"plugin:\x00notes", []any{"net"}, true},
		"a holder that is not UTF-8":        {"plugin:\xff", []any{"net"}, true},
		"a capability with a NUL":           {"plugin:notes", []any{"n\x00et"}, true},
		"a capability that is not UTF-8":    {"plugin:notes", []any{"\xc3"}, true},
	} {
		_, err := cli.Call(ctx, "grants.set", params...)
		var re *golibrpc.Error
		if !errors.As(err, &re) || re.Code != golibrpc.CodeInvalidParams || !strings.Contains(re.Message, "within their bounds") {
			t.Errorf("%s = %v; want invalid params that say the bounds", name, err)
		}
	}
	want := store.Grants{Rev: 1, Holders: map[string]map[string]bool{"plugin:notes": {"fs.read": true}}}
	if got, err := db.Grants(ctx, "standin"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("after the refused changes the store has %+v, %v; want %+v", got, err, want)
	}
}

// heldGrants is a store whose first SetGrants, once it has written, waits to be let go.
type heldGrants struct {
	*store.Store
	once    sync.Once
	wrote   chan struct{}
	release chan struct{}
}

func (h *heldGrants) SetGrants(ctx context.Context, product, holder string, caps []string, on bool) (store.Grants, error) {
	g, err := h.Store.SetGrants(ctx, product, holder, caps, on)
	h.once.Do(func() { close(h.wrote); <-h.release })
	return g, err
}

// A connection that says hello again, as another program, while a change of its own is under way:
// the event is the change's, with the program it was made for and the token it was made under. A
// change made after the second hello is the second program's.
func TestAHelloDuringAGrantsChangeDoesNotTakeItsEvent(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "grants.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	held := &heldGrants{Store: db, wrote: make(chan struct{}), release: make(chan struct{})}
	letGo := sync.OnceFunc(func() { close(held.release) })
	t.Cleanup(letGo)
	r := serveWith(t, WithPreferences(held), WithEvents(db))
	t.Cleanup(letGo) // before the server is stopped, whatever failed
	ctx := context.Background()
	cli, first, err := helloAs(r, Protocol, "first")
	if err != nil {
		t.Fatal(err)
	}
	set := make(chan error, 1)
	go func() {
		_, err := cli.Call(ctx, "grants.set", "plugin:notes", []any{"net"}, true)
		set <- err
	}()
	select {
	case <-held.wrote:
	case err := <-set:
		t.Fatalf("the change answered before it was let go: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the change never reached the store")
	}
	res, err := cli.Call(ctx, "sys.hello", map[string]any{"protocol": Protocol, "name": "second"})
	if err != nil {
		t.Fatal(err)
	}
	second, _ := res.(map[string]any)
	if second["client"] == first["client"] || second["client"] == nil {
		t.Fatalf("the second hello's token is %v, the first's %v; want two", second["client"], first["client"])
	}
	letGo()
	if err := <-set; err != nil {
		t.Fatal(err)
	}
	call(t, cli, "grants.set", "plugin:notes", []any{"exec"}, true)
	evs, _, _, err := db.Events(ctx, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var got [][2]string
	for _, e := range evs {
		if e.Kind == "grants.changed" {
			got = append(got, [2]string{e.Detail, e.Client})
		}
	}
	want := [][2]string{{"first", first["client"].(string)}, {"second", second["client"].(string)}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the changes logged %v; want each with its own program and token, %v", got, want)
	}
	for name, caps := range map[string]map[string]bool{"first": {"net": true}, "second": {"exec": true}} {
		if g, err := db.Grants(ctx, name); err != nil || !reflect.DeepEqual(g.Holders, map[string]map[string]bool{"plugin:notes": caps}) {
			t.Errorf("the grants of %q = %+v, %v; want %v", name, g, err, caps)
		}
	}
}

// grants.set over a connection logs one grants.changed, with the program's name as its detail and
// the caller's token; a read logs nothing, and neither does a change that is refused. The catalog
// shows that the verb logs.
func TestGrantsSetLogsOneEventWithTheProgramsNameAndTheCallersToken(t *testing.T) {
	r, db := grantsRig(t)
	ctx := context.Background()
	cli, hello, err := helloAs(r, Protocol, "standin")
	if err != nil {
		t.Fatal(err)
	}
	token, _ := hello["client"].(string)
	if token == "" {
		t.Fatalf("the hello gave no client token: %v", hello)
	}
	changed := func() []store.Event {
		evs, _, _, err := db.Events(ctx, 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		var out []store.Event
		for _, e := range evs {
			if e.Kind == "grants.changed" {
				out = append(out, store.Event{Kind: e.Kind, Workspace: e.Workspace, Client: e.Client, Detail: e.Detail})
			}
		}
		return out
	}
	call(t, cli, "grants.list")
	if got := changed(); len(got) != 0 {
		t.Errorf("a read logged %+v", got)
	}
	call(t, cli, "grants.set", "plugin:notes", []any{"net"}, true)
	want := []store.Event{{Kind: "grants.changed", Client: token, Detail: "standin"}}
	if got := changed(); !reflect.DeepEqual(got, want) {
		t.Errorf("one change logged %+v; want %+v", got, want)
	}
	if _, err := cli.Call(ctx, "grants.set", "", []any{"net"}, true); code(err) != golibrpc.CodeInvalidParams {
		t.Fatalf("a refused change = %v", err)
	}
	if got := changed(); !reflect.DeepEqual(got, want) {
		t.Errorf("after a refused change the log has %+v; want it as it was, %+v", got, want)
	}
	call(t, cli, "grants.set", "plugin:notes", []any{"net"}, true) // the same grant again: a change all the same
	if got := changed(); len(got) != 2 {
		t.Errorf("a second change, of what is already held, logged %d events in all; want 2", len(got))
	}
	md := New(Fixed(), "v").Catalog(Protocol, "").Markdown()
	if !strings.Contains(md, "| `grants.set` |") || !strings.Contains(md, "Logs `grants.changed`.") {
		t.Errorf("the catalog does not show that grants.set logs grants.changed")
	}
}
