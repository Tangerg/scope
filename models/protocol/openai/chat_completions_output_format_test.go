package openai

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/chat"
)

func TestOutputFormatMapsToChatAndResponsesNativeShapes(t *testing.T) {
	format, err := chat.NewJSONSchemaOutputFormat(chat.JSONSchemaConfig{
		Name: "answer", Description: "Answer payload",
		Schema: json.RawMessage(`{"type":"object","properties":{"value":{"type":"integer"}},"required":["value"],"additionalProperties":false}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	chatFormat, err := mapChatOutputFormat(&format)
	if err != nil {
		t.Fatal(err)
	}
	if chatFormat.OfJSONSchema == nil || chatFormat.OfJSONSchema.JSONSchema.Name != "answer" {
		t.Fatalf("Chat response_format = %#v", chatFormat)
	}

	responsesFormat, err := mapResponsesOutputFormat(&format)
	if err != nil {
		t.Fatal(err)
	}
	if responsesFormat.OfJSONSchema == nil || responsesFormat.OfJSONSchema.Name != "answer" {
		t.Fatalf("Responses text.format = %#v", responsesFormat)
	}
}

func TestOutputFormatRejectsADialectWithoutNativeShape(t *testing.T) {
	format, err := chat.NewJSONSchemaOutputFormat(chat.JSONSchemaConfig{
		Name: "answer", Schema: json.RawMessage(`{"type":"object"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	dialect := chatDialect{DialectConfig: DialectConfig{NativeOutputFormat: func(formatType chat.OutputFormatType) bool {
		return formatType != chat.OutputFormatJSONSchema
	}}}
	if err := dialect.validateOptions(chat.Options{OutputFormat: &format}); !errors.Is(err, chat.ErrUnsupportedOutputFormat) {
		t.Fatalf("validateOptions() error = %v, want ErrUnsupportedOutputFormat", err)
	}
}
