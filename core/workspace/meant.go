package workspace

import "context"

type meantKey struct{}

// Meant is ctx for a call that names a workspace and means the one with this UID
// (docs/decisions/contract.md#a-workspaces-uid-says-who-it-is): whoever resolves the name, under the lock
// that keeps it resolved, asks IsMeant. "" means whichever has the name.
func Meant(ctx context.Context, uid string) context.Context {
	if uid == "" {
		return ctx
	}
	return context.WithValue(ctx, meantKey{}, uid)
}

// IsMeant reports whether a workspace with this UID is the one ctx's call means.
func IsMeant(ctx context.Context, uid string) bool {
	want, ok := ctx.Value(meantKey{}).(string)
	return !ok || want == uid
}
