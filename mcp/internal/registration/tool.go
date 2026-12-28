package registration

import (
	"context"
	"fmt"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/tool"
)

type Tool struct {
	descriptor *sdkmcp.Tool
	handler    sdkmcp.ToolHandler
}

func NewTool(definition tool.Definition, handler sdkmcp.ToolHandler) Tool {
	descriptor := &sdkmcp.Tool{Name: definition.Name, Title: definition.Title, Description: definition.Description, InputSchema: definition.InputSchema.JSON()}
	if definition.OutputSchema.Valid() {
		descriptor.OutputSchema = definition.OutputSchema.JSON()
	}
	if definition.Effect == tool.EffectSafe {
		descriptor.Annotations = &sdkmcp.ToolAnnotations{ReadOnlyHint: true}
	}
	return Tool{descriptor: descriptor, handler: containPanics(handler)}
}

// The SDK invokes a handler on its own goroutine, where an HTTP recovery
// middleware cannot contain a panic.
func containPanics(handler sdkmcp.ToolHandler) sdkmcp.ToolHandler {
	return func(ctx context.Context, request *sdkmcp.CallToolRequest) (result *sdkmcp.CallToolResult, err error) {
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
func Register(server *sdkmcp.Server, tools ...Tool) error {
	staging := sdkmcp.NewServer(&sdkmcp.Implementation{}, nil)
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

func (t Tool) admit(server *sdkmcp.Server) (err error) {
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
