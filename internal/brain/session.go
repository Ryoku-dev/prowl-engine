package brain

import "context"

type sessionKey struct{}

// WithSession pins a request session, including an explicitly empty session.
func WithSession(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sessionKey{}, id)
}

// SessionID has no process-environment fallback.
func SessionID(ctx context.Context) string { id, _ := SessionFromContext(ctx); return id }
func SessionFromContext(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(sessionKey{}).(string)
	return id, ok
}
