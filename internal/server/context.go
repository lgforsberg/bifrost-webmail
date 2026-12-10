package server

import (
	"context"

	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

func withSession(ctx context.Context, sess *session.Session) context.Context {
	return session.WithSession(ctx, sess)
}

func SessionFromContext(ctx context.Context) *session.Session {
	return session.FromContext(ctx)
}
