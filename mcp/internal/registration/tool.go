package registration

import (
	"fmt"

	sdk "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/tool"
)

type Tool struct {
	descriptor *sdk.Tool
	handler    sdk.ToolHandler
}

func NewTool(definition tool.Definition, handler sdk.ToolHandler) Tool {
	// AddTool hands schemas to the SDK's own encoder. Pass the admitted
	// documents so it cannot reflect over Go storage or change numeric bounds.
	descriptor := &sdk.Tool{Name: definition.Name, Title: definition.Title, Description: definition.Description, InputSchema: definition.InputSchema.JSON()}
	if definition.OutputSchema.Valid() {
		descriptor.OutputSchema = definition.OutputSchema.JSON()
	}
	// Served calls carry no idempotency key, so only a safe Tool's promise
	// survives this boundary; IdempotentHint would overstate it.
	if definition.Effect == tool.EffectSafe {
		descriptor.Annotations = &sdk.ToolAnnotations{ReadOnlyHint: true}
	}
	return Tool{descriptor: descriptor, handler: handler}
}

// The SDK's descriptor validation is available only through AddTool, which
// panics on invalid protocol annotations. An unconnected server runs that same
// admission without publishing a partial catalog or owning any sessions.
// Descriptors are private snapshots shared by admission and installation.
func Register(server *sdk.Server, tools ...Tool) error {
	staging := sdk.NewServer(&sdk.Implementation{}, nil)
	for _, entry := range tools {
		if err := entry.admit(staging); err != nil {
			return err
		}
	}
	for _, entry := range tools {
		server.AddTool(entry.descriptor, entry.handler)
	}
	return nil
}

func (t Tool) admit(server *sdk.Server) (err error) {
	defer func() {
		switch failure := recover().(type) {
		case nil:
		case error:
			err = fmt.Errorf("mcp: tool registration: %w", failure)
		default:
			err = fmt.Errorf("mcp: tool registration panicked: %v", failure)
		}
	}()
	server.AddTool(t.descriptor, t.handler)
	return nil
}
