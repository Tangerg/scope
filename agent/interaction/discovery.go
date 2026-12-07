package interaction

import (
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// DiscoveryTool supplies a deterministic projection of a successful tool output.
// The ToolSet freezes the function when it binds the tool. Live execution and
// investigation project the same evidence without executing the tool again.
// Return nil for no disclosure, or an explicit empty Loaded list for no matches.
type DiscoveryTool interface {
	DiscoveryProjection() func(tool.Output) (*chat.ToolDiscoveryResult, error)
}
