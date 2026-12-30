package store

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// holders is a Grants' holders as the tests write them: holder → its capabilities.
func holders(pairs ...string) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for i := 0; i+1 < len(pairs); i += 2 {
		if out[pairs[i]] == nil {
			out[pairs[i]] = map[string]bool{}
		}
		out[pairs[i]][pairs[i+1]] = true
	}
	return out
}

// A program's grants: a grant, the same grant again, a revoke, and a revoke that leaves a holder
// with nothing. The count rises by one a call, whether a row changed or not, and a read answers
// what the last call answered. Runs on the engine openStore opens.
func TestGrantsAreKeptByProgramAndCounted(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	g, err := s.Grants(ctx, "standin")
	if err != nil || g.Rev != 0 || g.Holders == nil || len(g.Holders) != 0 {
		t.Fatalf("a program with no grants = %+v, %v; want rev 0 and an empty map that is not nil", g, err)
	}
	steps := []struct {
		name   string
		holder string
		caps   []string
		on     bool
		want   map[string]map[string]bool
	}{
		{"a grant", "plugin:notes", []string{"fs.read", "net"}, true, holders("plugin:notes", "fs.read", "plugin:notes", "net")},
		{"the same grant again", "plugin:notes", []string{"fs.read"}, true, holders("plugin:notes", "fs.read", "plugin:notes", "net")},
		{"another holder", "agent:gold", []string{"fs.read"}, true, holders("plugin:notes", "fs.read", "plugin:notes", "net", "agent:gold", "fs.read")},
		{"a revoke", "plugin:notes", []string{"net"}, false, holders("plugin:notes", "fs.read", "agent:gold", "fs.read")},
		{"a revoke of what is not held", "plugin:notes", []string{"net"}, false, holders("plugin:notes", "fs.read", "agent:gold", "fs.read")},
		{"a revoke that leaves a holder with nothing", "agent:gold", []string{"fs.read"}, false, holders("plugin:notes", "fs.read")},
	}
	for i, st := range steps {
		got, err := s.SetGrants(ctx, "standin", st.holder, st.caps, st.on)
		if err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if got.Rev != int64(i+1) || !reflect.DeepEqual(got.Holders, st.want) {
			t.Errorf("%s answered rev %d, %v; want rev %d, %v", st.name, got.Rev, got.Holders, i+1, st.want)
		}
		read, err := s.Grants(ctx, "standin")
		if err != nil || !reflect.DeepEqual(read, got) {
			t.Errorf("%s: a read after it = %+v, %v; want what the call answered, %+v", st.name, read, err, got)
		}
	}
	// A holder left with nothing has no entry, and no row.
	if _, held := steps[len(steps)-1].want["agent:gold"]; held {
		t.Fatal("the fixture's last step keeps the holder")
	}
	var rows int
	err = s.Read(ctx, func(tx *Tx) error {
		all, err := tx.t.grants.On(tx.tx).With(GrantProduct, "standin").With(GrantHolder, "agent:gold").Select()
		rows = len(all)
		return err
	})
	if err != nil || rows != 0 {
		t.Errorf("rows of a holder left with nothing = %d, %v; want none", rows, err)
	}
}

// One program's grants are no other's: each has its own rows and its own count.
func TestGrantsOfOneProgramAreNoOthers(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	for i := 0; i < 3; i++ {
		if _, err := s.SetGrants(ctx, "standin", "plugin:notes", []string{"fs.read"}, true); err != nil {
			t.Fatal(err)
		}
	}
	other, err := s.SetGrants(ctx, "another", "plugin:notes", []string{"fs.read", "net"}, true)
	if err != nil || other.Rev != 1 || !reflect.DeepEqual(other.Holders, holders("plugin:notes", "fs.read", "plugin:notes", "net")) {
		t.Errorf("another program's first change = %+v, %v; want its own rev 1 and its own grants alone", other, err)
	}
	first, err := s.Grants(ctx, "standin")
	if err != nil || first.Rev != 3 || !reflect.DeepEqual(first.Holders, holders("plugin:notes", "fs.read")) {
		t.Errorf("the first program afterwards = %+v, %v; want rev 3 and its own grant alone", first, err)
	}
	// the same holder and the same capability, held in both: only the other program's goes
	other, err = s.SetGrants(ctx, "another", "plugin:notes", []string{"fs.read"}, false)
	if err != nil || other.Rev != 2 || !reflect.DeepEqual(other.Holders, holders("plugin:notes", "net")) {
		t.Errorf("the other program's revoke = %+v, %v; want rev 2 and net alone", other, err)
	}
	first, err = s.Grants(ctx, "standin")
	if err != nil || first.Rev != 3 || !reflect.DeepEqual(first.Holders, holders("plugin:notes", "fs.read")) {
		t.Errorf("after the other program's revoke the first has %+v, %v; want it untouched", first, err)
	}
}

// Two changes made at one moment both land, and the count rises by two: the read of the count and
// its raise are one write transaction.
func TestTwoGrantChangesAtOnceBothLand(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	if _, err := s.SetGrants(ctx, "standin", "plugin:seed", []string{"seed"}, true); err != nil {
		t.Fatal(err)
	}
	const pairs = 8
	var wg sync.WaitGroup
	errc := make(chan error, 2*pairs)
	revs := make(chan int64, 2*pairs)
	start := make(chan struct{})
	for i := 0; i < 2*pairs; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			holder := "plugin:a"
			if i%2 == 1 {
				holder = "plugin:b"
			}
			g, err := s.SetGrants(ctx, "standin", holder, []string{"cap" + string(rune('a'+i))}, true)
			if err != nil {
				errc <- err
				return
			}
			revs <- g.Rev
		}(i)
	}
	close(start)
	wg.Wait()
	close(errc)
	close(revs)
	for err := range errc {
		t.Errorf("a change made beside others: %v", err)
	}
	seen := map[int64]bool{}
	for r := range revs {
		if seen[r] {
			t.Errorf("two changes answered the same rev %d", r)
		}
		seen[r] = true
	}
	g, err := s.Grants(ctx, "standin")
	if err != nil || g.Rev != 1+2*pairs {
		t.Errorf("after %d changes at once the count is %d, %v; want %d", 2*pairs, g.Rev, err, 1+2*pairs)
	}
	if len(g.Holders["plugin:a"]) != pairs || len(g.Holders["plugin:b"]) != pairs {
		t.Errorf("the changes that landed: %d for one holder and %d for the other; want %d each", len(g.Holders["plugin:a"]), len(g.Holders["plugin:b"]), pairs)
	}
}

// Each bound refuses, and a refused change writes nothing: not its rows, and not the count.
func TestAGrantPastItsBoundsIsRefusedAndWritesNothing(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	before, err := s.SetGrants(ctx, "standin", "plugin:notes", []string{"fs.read"}, true)
	if err != nil {
		t.Fatal(err)
	}
	many := make([]string, MaxGrantChange+1)
	for i := range many {
		many[i] = "c" + strings.Repeat("x", i)
	}
	refused := []struct {
		name            string
		product, holder string
		caps            []string
	}{
		{"no product", "", "plugin:notes", []string{"net"}},
		{"a product past its bound", strings.Repeat("p", MaxGrantProduct+1), "plugin:notes", []string{"net"}},
		{"no holder", "standin", "", []string{"net"}},
		{"a holder past its bound", "standin", strings.Repeat("h", MaxGrantHolder+1), []string{"net"}},
		{"no capability", "standin", "plugin:notes", nil},
		{"an empty capability", "standin", "plugin:notes", []string{""}},
		{"an empty capability among others", "standin", "plugin:notes", []string{"net", "", "exec"}},
		{"a capability past its bound", "standin", "plugin:notes", []string{strings.Repeat("c", MaxGrantCapability+1)}},
		{"more capabilities than one call takes", "standin", "plugin:notes", many},
		{"a product with a NUL", "stand\x00in", "plugin:notes", []string{"net"}},
		{"a product that is not UTF-8", "stand\xffin", "plugin:notes", []string{"net"}},
		{"a holder with a NUL", "standin", "plugin:\x00notes", []string{"net"}},
		{"a holder that is not UTF-8", "standin", "plugin:\xff", []string{"net"}},
		{"a capability with a NUL", "standin", "plugin:notes", []string{"net", "ex\x00ec"}},
		{"a capability that is not UTF-8", "standin", "plugin:notes", []string{"net", "\xc3"}},
	}
	for _, on := range []bool{true, false} {
		for _, r := range refused {
			got, err := s.SetGrants(ctx, r.product, r.holder, r.caps, on)
			if !errors.Is(err, ErrGrant) {
				t.Errorf("%s (on=%v) = %v; want ErrGrant", r.name, on, err)
			}
			if got.Holders == nil || len(got.Holders) != 0 || got.Rev != 0 {
				t.Errorf("%s (on=%v) answered %+v; want nothing", r.name, on, got)
			}
		}
	}
	after, err := s.Grants(ctx, "standin")
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Errorf("after the refused changes the grants are %+v, %v; want them as they were, %+v", after, err, before)
	}
	var revRows int
	err = s.Read(ctx, func(tx *Tx) error {
		all, err := tx.t.grantRevs.On(tx.tx).Select()
		revRows = len(all)
		return err
	})
	if err != nil || revRows != 1 {
		t.Errorf("rows of counts after the refused changes = %d, %v; want the one program's alone", revRows, err)
	}
}

// What is at its bound is kept whole: a product of 64 bytes, a holder of 256, a capability of 64,
// and 32 capabilities in one call. And a name with a quote in it is a name like any other, as a
// holder and as a product.
func TestGrantsAtTheirBoundsAndWithQuotesAreKeptWhole(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	product := strings.Repeat("p", MaxGrantProduct)
	holder := strings.Repeat("h", MaxGrantHolder)
	caps := make([]string, MaxGrantChange)
	for i := range caps {
		caps[i] = strings.Repeat("c", MaxGrantCapability-2) + string(rune('a'+i/26)) + string(rune('a'+i%26))
	}
	g, err := s.SetGrants(ctx, product, holder, caps, true)
	if err != nil {
		t.Fatalf("a change at every bound: %v", err)
	}
	if len(g.Holders) != 1 || len(g.Holders[holder]) != MaxGrantChange {
		t.Fatalf("kept %d holders and %d capabilities; want 1 and %d", len(g.Holders), len(g.Holders[holder]), MaxGrantChange)
	}
	for _, c := range caps {
		if !g.Holders[holder][c] {
			t.Errorf("a capability of %d bytes was not kept whole", len(c))
		}
	}
	quoted, name := `it's "one"; DROP TABLE product_grant; --`, `plug'in:"x"`
	if _, err := s.SetGrants(ctx, quoted, name, []string{"fs.read"}, true); err != nil {
		t.Fatalf("a product and a holder with quotes: %v", err)
	}
	got, err := s.Grants(ctx, quoted)
	if err != nil || got.Rev != 1 || !reflect.DeepEqual(got.Holders, holders(name, "fs.read")) {
		t.Errorf("read back = %+v, %v; want the one grant under those names", got, err)
	}
	if still, err := s.Grants(ctx, product); err != nil || len(still.Holders[holder]) != MaxGrantChange {
		t.Errorf("the other program afterwards has %d capabilities, %v; want %d", len(still.Holders[holder]), err, MaxGrantChange)
	}
}
