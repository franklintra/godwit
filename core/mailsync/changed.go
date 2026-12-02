package mailsync

import (
	"context"

	"github.com/godwit-email/godwit/backend"
)

type changedKey struct{}

// WithChanged returns ctx carrying changed, which a sync round started under
// it passes on as backend.SyncRequest.Changed: the folders the server
// reported changed since the round began, taken once each. The background
// worker sets it from its Watch, so an IDLE wake during a long round syncs
// the inbox again before the round goes on.
func WithChanged(ctx context.Context, changed func() []backend.FolderRef) context.Context {
	return context.WithValue(ctx, changedKey{}, changed)
}

func changedFrom(ctx context.Context) func() []backend.FolderRef {
	f, _ := ctx.Value(changedKey{}).(func() []backend.FolderRef)
	return f
}
