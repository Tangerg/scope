package interaction

import (
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// DirectResultTool is a Tool whose successful results end the Interaction
// without another model call. It takes effect only when every call of a model
// response is to such a tool.
type DirectResultTool interface {
	// ReturnsDirectResult is read once, by NewToolSet.
	ReturnsDirectResult() bool
}

// ConcurrentTool is a Tool whose calls may overlap with other calls of the same
// model response. The calls of any other Tool run alone. A call that waits for
// input counts as active until it has its result.
type ConcurrentTool interface {
	// ConcurrencyPolicy returns the function that decides which calls may
	// overlap. Calls with the same non-empty key do not overlap within one
	// response. Nil makes every call run alone. NewToolSet reads the function
	// once. It keeps the rules for Step callbacks of
	// [github.com/Tangerg/scope/agent].
	ConcurrencyPolicy() func(tool.Invocation) (key string, concurrent bool)
}

// DiscoveryTool is a Tool whose output discloses deferred tools. NewToolSet
// reads the function once. Given a successful output, the function returns what
// it discloses: nil for nothing, or an empty Loaded list for a search without a
// match. It must be deterministic.
type DiscoveryTool interface {
	DiscoveryProjection() func(tool.Output) (*chat.ToolDiscoveryResult, error)
}
