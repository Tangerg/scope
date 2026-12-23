package interaction

import (
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// DirectResultTool is an optional Tool capability declaring that a successful
// model-requested batch containing only such tools returns its ordered results
// directly instead of making another model call. The declaration is frozen by
// NewToolSet; a panic or capability-resolution error rejects construction.
type DirectResultTool interface {
	// ReturnsDirectResult is read once by NewToolSet; it must not depend on
	// mutable state or perform I/O.
	ReturnsDirectResult() bool
}

// ConcurrentTool declares which of its calls may overlap with the other calls
// of one model response, delegates included. Tools without a policy, or calls
// returning concurrent=false, execute alone. A non-empty key names a mutually
// exclusive resource: calls with the same key in that response never overlap.
// Cross-Process resource coordination, such as with a delegated child, remains
// the Tool owner's job.
//
// Each call keeps its own Effect and may wait for external input while siblings
// continue. The limit counts a waiting call as active until its Tool result is
// complete. Pure scheduling declarations may be reevaluated during recovery.
type ConcurrentTool interface {
	// ConcurrencyPolicy returns an immutable classifier, frozen at ToolSet
	// construction. It must not retain the Tool or any execution backend,
	// including through a bound method or closure. Nil requires exclusive calls.
	// The classifier receives an admitted invocation and must be deterministic,
	// bounded, side-effect-free, concurrent-safe, and not retain its input.
	// Its identity and captured configuration belong in the ToolSet Revision.
	ConcurrencyPolicy() func(tool.Invocation) (key string, concurrent bool)
}

// DiscoveryTool supplies a deterministic projection of a successful tool output.
// The ToolSet freezes the function when it binds the tool. Live execution and
// investigation project the same evidence without executing the tool again.
// Return nil for no disclosure, or an explicit empty Loaded list for no matches.
type DiscoveryTool interface {
	DiscoveryProjection() func(tool.Output) (*chat.ToolDiscoveryResult, error)
}
