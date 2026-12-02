package chat

import (
	"context"
	"fmt"
	"testing"

	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"

	corechat "github.com/Tangerg/scope/core/chat"
	toolcontract "github.com/Tangerg/scope/core/tool"
)

// The error.type values are a public contract for label filters, so each is
// written out rather than taken from the constants that produce it.
func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for _, test := range []struct {
		cause error
		want  string
	}{
		{context.Canceled, "context.canceled"},
		{context.DeadlineExceeded, "context.deadline_exceeded"},
		{corechat.ErrInvalidRequest, "chat.invalid_request"},
		{corechat.ErrInvalidResponse, "chat.invalid_response"},
		{corechat.ErrInvalidMessage, "chat.invalid_message"},
		{corechat.ErrInvalidPart, "chat.invalid_part"},
		{corechat.ErrInvalidToolCall, "chat.invalid_tool_call"},
		{corechat.ErrInvalidToolResult, "chat.invalid_tool_result"},
		{toolcontract.ErrInvalidDefinition, "chat.invalid_tool_definition"},
		{corechat.ErrInvalidOutputFormat, "chat.invalid_output_format"},
		{corechat.ErrInvalidOptions, "chat.invalid_options"},
		{corechat.ErrInvalidUsage, "chat.invalid_usage"},
		{corechat.ErrNilStream, "chat.nil_stream"},
	} {
		attribute := errorTypeAttribute(fmt.Errorf("provider: %w", test.cause))
		if attribute.Key != semconv.ErrorTypeKey || attribute.Value.AsString() != test.want {
			t.Errorf("%v: error.type = %s=%q, want %q", test.cause, attribute.Key, attribute.Value.AsString(), test.want)
		}
	}
}
