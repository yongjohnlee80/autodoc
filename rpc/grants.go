package rpc

import (
	"context"
	"strings"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/store"
)

// THE GRANTS OF ANOTHER PROGRAM — what a holder (a script, a plugin, an agent) may use in a program
// that is not AutoDoc and that runs on this daemon: the store's, by the name the program's hello
// gave (docs/decisions/contract.md). AutoDoc's own grants are the lua.grants preference.

type grantsSet struct {
	Holder       string   `param:"holder" doc:"a script's name, plugin:<name> or agent:<codename>"`
	Capabilities []string `param:"capabilities" doc:"the capabilities to give or take back"`
	On           bool     `param:"on" doc:"true gives them, false takes them back"`
}

// grantsProduct is the program whose grants the request may read and change: the name its session's
// hello gave (requestIdent). A session with no name has none, nor one whose name the store cannot
// keep (store.IsGrantProduct). Neither has any name that begins "autodoc": the UI's (TUIName), the
// CLI's (CLIName) and the restart helper's are AutoDoc's own, whose grants are the lua.grants
// preference. These verbs never write for it.
//
// The name partitions; it does not authenticate. Whatever reaches the daemon's socket can say any
// name, and the socket is the user's own.
func grantsProduct(ctx context.Context) (string, error) {
	name := requestIdent(ctx).name
	if strings.HasPrefix(name, "autodoc") || !store.IsGrantProduct(name) {
		return "", errNoGrants // CodeUnsupported, as errNoPreferences is
	}
	return name, nil
}

func (s *Server) grantsVerbs() []module.Verb {
	list := module.Handle(module.Contract{Verb: "grants.list", Effect: module.EffectRead, Since: 56, Audience: module.AudienceInternal,
		Result: "{rev, holders: {holder: {capability: true}}}", Errors: []int64{CodeUnsupported},
		Doc: "The grants of the program this session said hello as, and the count of the changes made to them."},
		func(ctx context.Context, _ struct{}) (store.Grants, error) {
			product, err := grantsProduct(ctx)
			if err != nil || s.grants == nil {
				return store.Grants{}, errNoGrants
			}
			return s.grants.Grants(ctx, product)
		})
	set := module.Handle(module.Contract{Verb: "grants.set", Effect: module.EffectSettings, Since: 56, Audience: module.AudienceInternal,
		Result: "{rev, holders: {holder: {capability: true}}}", Errors: []int64{CodeUnsupported, golibrpc.CodeInvalidParams},
		Event: &module.EventSpec{Kind: "grants.changed"}, // what the catalog shows; Events below makes the entry
		Doc:   "Gives a holder capabilities, or takes them back, in the grants of the program this session said hello as. Answers the grants after the change."},
		func(ctx context.Context, p grantsSet) (store.Grants, error) {
			product, err := grantsProduct(ctx)
			if err != nil || s.grants == nil {
				return store.Grants{}, errNoGrants
			}
			return s.grants.SetGrants(ctx, product, p.Holder, p.Capabilities, p.On)
		})
	// The event's detail is the program's name, which no param carries: the request's own ident,
	// so it is the program the change was made for. A success had a product, so none here is no event.
	set.Events = func(ctx context.Context, _ []any, _ any) []module.Event {
		product, err := grantsProduct(ctx)
		if err != nil {
			return nil
		}
		return []module.Event{{Kind: "grants.changed", Detail: product}}
	}
	return []module.Verb{list, set}
}
