package mcp

import (
	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/tool"
)

var _ ToolConcurrencyPolicy = AnnotatedReadOnlyConcurrencyPolicy

// AnnotatedReadOnlyConcurrencyPolicy lets the calls of a tool overlap if its
// server declares it read-only and not destructive. Use it only for a server
// whose annotations are trusted.
func AnnotatedReadOnlyConcurrencyPolicy(_, _ string, annotations sdkmcp.ToolAnnotations, _ tool.Invocation) (key string, concurrent bool) {
	if !annotations.ReadOnlyHint {
		return "", false
	}
	if destructive := annotations.DestructiveHint; destructive != nil && *destructive {
		return "", false
	}
	return "", true
}
