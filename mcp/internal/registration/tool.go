package registration

import (
	"context"
	"fmt"

	sdk "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/tool"
)

type Tool struct {
	descriptor *sdk.Tool
	handler    sdk.ToolHandler
}

func NewTool(definition tool.Definition, handler sdk.ToolHandler) Tool {
	descriptor := &sdk.Tool{Name: definition.Name, Title: definition.Title, Description: definition.Description, InputSchema: definition.InputSchema.JSON()}
	if definition.OutputSchema.Valid() {
		descriptor.OutputSchema = definition.OutputSchema.JSON()
	}
	if definition.Effect == tool.EffectSafe {
		descriptor.Annotations = &sdk.ToolAnnotations{ReadOnlyHint: true}
	}
	return Tool{descriptor: descriptor, handler: containPanics(handler)}
}

// The SDK invokes a handler on its own goroutine, where an HTTP recovery
// middleware cannot contain a panic.
func containPanics(handler sdk.ToolHandler) sdk.ToolHandler {
	return func(ctx context.Context, request *sdk.CallToolRequest) (result *sdk.CallToolResult, err error) {
		defer func() {
			switch defect := recover().(type) {
			case nil:
			case error:
				result, err = nil, NoResult(fmt.Errorf("mcp: tool handler panicked: %w", defect))
			default:
				result, err = nil, NoResult(fmt.Errorf("mcp: tool handler panicked: %v", defect))
			}
		}()
		return handler(ctx, request)
	}
}

// The SDK validates a descriptor only inside AddTool, which panics when it refuses
// one.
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
