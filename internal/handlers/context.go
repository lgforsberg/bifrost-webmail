package handlers

import (
	"context"

	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

func sessionFromContext(ctx context.Context) *session.Session {
	return session.FromContext(ctx)
}
