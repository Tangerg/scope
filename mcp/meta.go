package mcp

import (
	"context"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

// RequestMetaFunc returns the _meta to send with one call. ctx is the context
// of that call.
type RequestMetaFunc func(ctx context.Context, invocation toolcontract.Invocation) sdkmcp.Meta
