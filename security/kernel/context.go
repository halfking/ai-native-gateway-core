package kernel

import "context"

// snapshotCtxKey is the context key under which a request-scoped P1 snapshot
// is carried through the v1 request path (input middleware → handler → armor
// judge → response interceptor chain) so every enforcement point reuses the
// same pinned profile, policy version, and plugin bindings.
type snapshotCtxKey struct{}

// WithRequestSnapshot stores a pinned snapshot on ctx.
func WithRequestSnapshot(ctx context.Context, snap *RequestSnapshot) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if snap == nil {
		return ctx
	}
	return context.WithValue(ctx, snapshotCtxKey{}, snap)
}

// RequestSnapshotFromContext returns the pinned snapshot stored on ctx, if any.
func RequestSnapshotFromContext(ctx context.Context) *RequestSnapshot {
	if ctx == nil {
		return nil
	}
	snap, _ := ctx.Value(snapshotCtxKey{}).(*RequestSnapshot)
	return snap
}
