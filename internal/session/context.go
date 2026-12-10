package session

import "context"

type contextKey string

const sessCtxKey contextKey = "webmail_session"

func WithSession(ctx context.Context, sess *Session) context.Context {
	return context.WithValue(ctx, sessCtxKey, sess)
}

func FromContext(ctx context.Context) *Session {
	sess, _ := ctx.Value(sessCtxKey).(*Session)
	return sess
}
