package mcp

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

type descriptorSnapshot struct {
	remoteName      string
	definition      toolcontract.Definition
	toolAnnotations sdkmcp.ToolAnnotations
}

func newDescriptorSnapshot(descriptor sdkmcp.Tool, publicName string) (descriptorSnapshot, error) {
	if descriptor.Name == "" {
		return descriptorSnapshot{}, errors.New("mcp: descriptor name must not be empty")
	}
	raw, err := jsonv2.Marshal(descriptor.InputSchema)
	if err != nil {
		return descriptorSnapshot{}, fmt.Errorf("mcp: encode tool input schema: %w", err)
	}
	input, err := jsonschema.Parse(raw)
	if err != nil {
		return descriptorSnapshot{}, fmt.Errorf("mcp: input schema: %w", err)
	}
	definition := toolcontract.Definition{
		Name: publicName, Title: displayTitle(descriptor), Description: descriptor.Description, InputSchema: input,
	}
	if err := definition.Validate(); err != nil {
		return descriptorSnapshot{}, err
	}
	snapshot := descriptorSnapshot{remoteName: descriptor.Name, definition: definition}
	if descriptor.OutputSchema != nil {
		raw, err := jsonv2.Marshal(descriptor.OutputSchema)
		if err != nil {
			return descriptorSnapshot{}, fmt.Errorf("mcp: encode tool output schema: %w", err)
		}
		compiled, err := jsonschema.Parse(raw)
		if err != nil {
			return descriptorSnapshot{}, fmt.Errorf("mcp: output schema: %w", err)
		}
		snapshot.definition.OutputSchema = compiled
	}
	if descriptor.Annotations != nil {
		snapshot.toolAnnotations = cloneToolAnnotations(*descriptor.Annotations)
	}
	return snapshot, nil
}

func cloneToolAnnotations(annotations sdkmcp.ToolAnnotations) sdkmcp.ToolAnnotations {
	if annotations.DestructiveHint != nil {
		annotations.DestructiveHint = new(*annotations.DestructiveHint)
	}
	if annotations.OpenWorldHint != nil {
		annotations.OpenWorldHint = new(*annotations.OpenWorldHint)
	}
	return annotations
}

// displayTitle follows MCP's display precedence: the Tool's title, then the
// title its annotations carried before Tools had one.
func displayTitle(descriptor sdkmcp.Tool) string {
	if descriptor.Title != "" || descriptor.Annotations == nil {
		return descriptor.Title
	}
	return descriptor.Annotations.Title
}
