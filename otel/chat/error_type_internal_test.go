package chat

import (
	"fmt"
	"testing"

	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for _, test := range []struct {
		cause error
		want  string
	}{
		{chat.ErrInvalidRequest, "chat.invalid_request"},
		{chat.ErrInvalidResponse, "chat.invalid_response"},
		{chat.ErrInvalidMessage, "chat.invalid_message"},
		{chat.ErrInvalidPart, "chat.invalid_part"},
		{chat.ErrInvalidToolCall, "chat.invalid_tool_call"},
		{chat.ErrInvalidToolResult, "chat.invalid_tool_result"},
		{tool.ErrInvalidDefinition, "chat.invalid_tool_definition"},
		{chat.ErrInvalidOutputFormat, "chat.invalid_output_format"},
		{chat.ErrInvalidOptions, "chat.invalid_options"},
		{chat.ErrInvalidUsage, "chat.invalid_usage"},
		{chat.ErrNilStream, "chat.nil_stream"},
	} {
		attribute := errorTypeAttribute(fmt.Errorf("provider: %w", test.cause))
		if attribute.Key != semconv.ErrorTypeKey || attribute.Value.AsString() != test.want {
			t.Errorf("%v: error.type = %s=%q, want %q", test.cause, attribute.Key, attribute.Value.AsString(), test.want)
		}
	}
}
