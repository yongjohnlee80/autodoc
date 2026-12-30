package store

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/yongjohnlee80/golib/dao"
	"github.com/yongjohnlee80/golib/errs"
)

// THE GRANTS OF ANOTHER PROGRAM — what a holder (a script, a plugin, an agent) may use in a program
// that is not AutoDoc, by that program's name: the store's, not a workspace's. AutoDoc's own grants
// are the lua.grants preference, and are not kept here.

// Grants are one product's grants, and the count of the changes made to them.
type Grants struct {
	Rev     int64                      `json:"rev"`
	Holders map[string]map[string]bool `json:"holders"` // holder → capability → true; never nil
}

// The bounds a change is held to. A holder is a script's name, plugin:<name> or agent:<codename>.
const (
	MaxGrantProduct    = 64  // bytes: a hello's name
	MaxGrantHolder     = 256 // bytes
	MaxGrantCapability = 64  // bytes
	MaxGrantChange     = 32  // capabilities in one call
)

// ErrGrant is a change refused: no product, no holder, no capability, or one past its bound or not text both engines keep.
var ErrGrant = errs.Sentinel(errs.ErrInvalidArgument, "store: a grant needs a product, a holder and capabilities within their bounds")

// Grants reads product's grants in one read transaction: the rev is the rows' own.
func (s *Store) Grants(ctx context.Context, product string) (Grants, error) {
	g := Grants{Holders: map[string]map[string]bool{}}
	err := s.Read(ctx, func(tx *Tx) (err error) { g, err = grantsOf(tx, product); return err })
	return g, err
}

// SetGrants adds caps to holder's grants in product, or takes them out, and raises the product's
// count by one, in one write transaction. It answers the product's grants after it.
func (s *Store) SetGrants(ctx context.Context, product, holder string, caps []string, on bool) (Grants, error) {
	if !grantOK(product, holder, caps) {
		return Grants{Holders: map[string]map[string]bool{}}, ErrGrant
	}
	g := Grants{Holders: map[string]map[string]bool{}}
	err := s.Write(ctx, func(tx *Tx) (err error) {
		for _, c := range caps {
			if on {
				err = tx.t.grants.On(tx.tx).Set(GrantProduct, product).Set(GrantHolder, holder).Set(GrantCapability, c).Upsert()
			} else {
				err = tx.t.grants.On(tx.tx).With(GrantProduct, product).With(GrantHolder, holder).With(GrantCapability, c).Delete()
			}
			if err != nil {
				return err
			}
		}
		if g, err = grantsOf(tx, product); err != nil {
			return err
		}
		// One a call, whether a row changed or not: an answer's rev says which call it follows,
		// and a window orders its answers by it.
		g.Rev++
		return tx.t.grantRevs.On(tx.tx).Set(GrantRevProduct, product).Set(GrantRevRev, g.Rev).Upsert()
	})
	if err != nil {
		return Grants{Holders: map[string]map[string]bool{}}, err
	}
	return g, nil
}

// grantsOf is product's rows and its count as tx sees them. No row of product_grant_rev: rev 0.
func grantsOf(tx *Tx, product string) (Grants, error) {
	g := Grants{Holders: map[string]map[string]bool{}}
	rows, err := tx.t.grants.On(tx.tx).With(GrantProduct, product).OrderBy(dao.Asc(ByKey)).Select()
	if err != nil {
		return g, err
	}
	for _, r := range rows {
		if g.Holders[r.Holder] == nil {
			g.Holders[r.Holder] = map[string]bool{}
		}
		g.Holders[r.Holder][r.Capability] = true
	}
	rev, err := tx.t.grantRevs.On(tx.tx).With(GrantRevProduct, product).Get(GrantRevRev)
	switch {
	case errors.Is(err, dao.ErrNoRows):
	case err != nil:
		return g, err
	default:
		g.Rev = rev.Rev
	}
	return g, nil
}

// IsGrantProduct reports whether name can be a program's name here (grantText, MaxGrantProduct).
func IsGrantProduct(name string) bool { return grantText(name, MaxGrantProduct) }

// grantText is a text both engines keep: 1 to limit bytes of valid UTF-8 with no NUL. PostgreSQL's
// text holds neither a NUL nor bytes that are not UTF-8; SQLite's would, and the two would differ.
func grantText(s string, limit int) bool {
	return s != "" && len(s) <= limit && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// grantOK is a change within its bounds: product, holder and each of caps a grantText of its bound,
// and 1 to MaxGrantChange of caps.
func grantOK(product, holder string, caps []string) bool {
	if !IsGrantProduct(product) || !grantText(holder, MaxGrantHolder) {
		return false
	}
	if len(caps) < 1 || len(caps) > MaxGrantChange {
		return false
	}
	for _, c := range caps {
		if !grantText(c, MaxGrantCapability) {
			return false
		}
	}
	return true
}
