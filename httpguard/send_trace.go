package httpguard

import (
	"context"
	"net/http/httptrace"
	"sync/atomic"
)

// WithSendTrace returns a context for the requests of one call, and sent, which
// reports whether a server can have received one of them. It reports false only
// if a transport told [httptrace] that it looked for a connection and none told
// it that it got one. A transport that tells nothing can have sent a request.
func WithSendTrace(ctx context.Context) (traced context.Context, sent func() bool) {
	var wanted, found atomic.Bool
	traced = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn: func(string) { wanted.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { found.Store(true) },
	})
	return traced, func() bool { return found.Load() || !wanted.Load() }
}
