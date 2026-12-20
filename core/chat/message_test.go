package chat_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
	toolcontract "github.com/Tangerg/scope/core/tool"
)

func mustImage(t *testing.T) *media.Media {
	t.Helper()
	image, err := media.NewBytes("image/png", []byte("png"))
	if err != nil {
		t.Fatal(err)
	}
	return image
}

func validToolCall() chat.ToolCall {
	return chat.ToolCall{ID: "call-1", Name: "weather", Arguments: `{"city":"Paris"}`}
}

func validToolResult() chat.ToolResult {
	output, err := toolcontract.NewJSONOutput(json.RawMessage(`{"temperature":20}`))
	if err != nil {
		panic(err)
	}
	return chat.ToolResult{ID: "call-1", Name: "weather", Output: output}
}

func TestNewMessageOwnsItsParts(t *testing.T) {
	parts := []chat.Part{chat.NewTextPart("hello")}
	user := chat.NewUserMessage(parts...)
	parts[0] = chat.NewTextPart("changed")
	if user.Parts[0].Text != "hello" {
		t.Fatalf("NewUserMessage retained caller slice: %+v", user.Parts)
	}
}

func TestMessageValidateRolePartMatrix(t *testing.T) {
	image := mustImage(t)
	tests := []chat.Message{
		chat.NewSystemMessage("rules"),
		chat.NewUserMessage(chat.NewTextPart("question"), chat.NewMediaPart(image)),
		chat.NewAssistantMessage(
			chat.NewReasoningPart("thinking", []byte("signature")),
			chat.NewTextPart("answer"),
			chat.NewToolCallPart(validToolCall()),
			chat.NewRefusalPart("cannot continue"),
			chat.NewMediaPart(image),
		),
		chat.NewToolMessage(validToolResult()),
	}
	for _, message := range tests {
		if err := message.Validate(); err != nil {
			t.Errorf("Validate(%+v): %v", message, err)
		}
	}
}

func TestMessageValidateRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name string
		msg  chat.Message
	}{
		{name: "unknown role", msg: chat.Message{Role: "future", Parts: []chat.Part{chat.NewTextPart("x")}}},
		{name: "no parts", msg: chat.Message{Role: chat.RoleUser}},
		{name: "empty assistant", msg: chat.Message{Role: chat.RoleAssistant}},
		{name: "user metadata only", msg: chat.Message{Role: chat.RoleUser, Metadata: modeltest.Metadata(t, map[string]json.RawMessage{"native": json.RawMessage(`{}`)})}},
		{name: "system metadata only", msg: chat.Message{Role: chat.RoleSystem, Metadata: modeltest.Metadata(t, map[string]json.RawMessage{"native": json.RawMessage(`{}`)})}},
		{name: "tool metadata only", msg: chat.Message{Role: chat.RoleTool, Metadata: modeltest.Metadata(t, map[string]json.RawMessage{"native": json.RawMessage(`{}`)})}},
		{name: "system media", msg: chat.Message{Role: chat.RoleSystem, Parts: []chat.Part{chat.NewMediaPart(mustImage(t))}}},
		{name: "user reasoning", msg: chat.Message{Role: chat.RoleUser, Parts: []chat.Part{chat.NewReasoningPart("why", nil)}}},
		{name: "assistant tool result", msg: chat.Message{Role: chat.RoleAssistant, Parts: []chat.Part{chat.NewToolResultPart(validToolResult())}}},
		{name: "tool text", msg: chat.Message{Role: chat.RoleTool, Parts: []chat.Part{chat.NewTextPart("result")}}},
		{name: "invalid nested part", msg: chat.Message{Role: chat.RoleUser, Parts: []chat.Part{{Kind: chat.PartText}}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.msg.Validate(); !errors.Is(err, chat.ErrInvalidMessage) {
				t.Fatalf("Validate error = %v, want ErrInvalidMessage", err)
			}
		})
	}
}

func TestMessagePreservesMetadataOnlyAssistant(t *testing.T) {
	message := chat.Message{Role: chat.RoleAssistant, Metadata: modeltest.Metadata(t, map[string]json.RawMessage{"native": json.RawMessage(`{"replay":[{"id":"server-call"}]}`)})}
	encoded, err := jsonv2.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	var decoded chat.Message
	if err := jsonv2.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Role != message.Role || len(decoded.Parts) != 0 || !reflect.DeepEqual(decoded.Metadata, message.Metadata) {
		t.Fatalf("metadata-only assistant changed: %#v", decoded)
	}
	if err := message.Metadata.Set("native", json.RawMessage(`{`)); !errors.Is(err, metadata.ErrInvalidValue) || !message.Metadata.Equal(decoded.Metadata) {
		t.Fatalf("invalid replay metadata replaced valid state: %v", err)
	}

}

func TestMessageJSONRoundTrip(t *testing.T) {
	image := mustImage(t)
	if err := image.Metadata.Set("source", "fixture"); err != nil {
		t.Fatal(err)
	}

	messages := []chat.Message{
		chat.NewSystemMessage("rules"),
		chat.NewUserMessage(chat.NewTextPart("question"), chat.NewMediaPart(image)),
		chat.NewAssistantMessage(
			chat.NewReasoningPart("thinking", []byte("signature")),
			chat.NewTextPart("answer"),
			chat.NewToolCallPart(validToolCall()),
		),
		chat.NewToolMessage(validToolResult()),
	}
	for i := range messages {
		if err := messages[i].Metadata.Set("index", i); err != nil {
			t.Fatal(err)
		}

		encoded, err := jsonv2.Marshal(messages[i])
		if err != nil {
			t.Fatalf("messages[%d] Marshal: %v", i, err)
		}
		if !strings.Contains(string(encoded), `"role":"`+string(messages[i].Role)+`"`) || !strings.Contains(string(encoded), `"kind":"`) {
			t.Fatalf("messages[%d] missing discriminators: %s", i, encoded)
		}

		var got chat.Message
		if err := jsonv2.Unmarshal(encoded, &got); err != nil {
			t.Fatalf("messages[%d] Unmarshal: %v", i, err)
		}
		if !reflect.DeepEqual(got, messages[i]) {
			t.Fatalf("messages[%d] round trip = %#v, want %#v", i, got, messages[i])
		}
	}
}

func TestMessageUnmarshalRejectsUnknownRoleWithoutMutatingReceiver(t *testing.T) {
	got := chat.NewSystemMessage("keep")
	err := jsonv2.Unmarshal([]byte(`{"role":"future","parts":[{"kind":"text","text":"replace"}]}`), &got)
	if !errors.Is(err, chat.ErrInvalidMessage) {
		t.Fatalf("Unmarshal error = %v, want ErrInvalidMessage", err)
	}
	if got.Role != chat.RoleSystem || got.Parts[0].Text != "keep" {
		t.Fatalf("failed Unmarshal mutated receiver: %+v", got)
	}
}

func TestMessageToolCallsAreUniquelyIdentified(t *testing.T) {
	first := chat.ToolCall{ID: "call-1", Name: "lookup", Arguments: `{}`}
	second := chat.ToolCall{ID: "call-2", Name: "lookup", Arguments: `{}`}
	assistant := chat.NewAssistantMessage(chat.NewTextPart("checking"), chat.NewToolCallPart(first), chat.NewToolCallPart(second))
	if err := assistant.Validate(); err != nil {
		t.Fatal(err)
	}
	if !assistant.HasToolCalls() {
		t.Fatal("missed calls after assistant text")
	}
	if got := assistant.ToolCalls(); !reflect.DeepEqual(got, []chat.ToolCall{first, second}) {
		t.Fatalf("ToolCalls() = %+v", got)
	}
	user := chat.NewUserMessage(chat.NewTextPart("hi"))
	if calls := user.ToolCalls(); user.HasToolCalls() || calls != nil {
		t.Fatalf("user message proposed calls: %+v", calls)
	}
	duplicateCall := chat.NewAssistantMessage(chat.NewToolCallPart(first), chat.NewToolCallPart(first))
	result := chat.ToolResult{ID: "call-1", Name: "lookup", Output: toolcontract.NewTextOutput("done")}
	duplicateResult := chat.NewToolMessage(result, result)
	for _, message := range []chat.Message{duplicateCall, duplicateResult} {
		if err := message.Validate(); !errors.Is(err, chat.ErrInvalidMessage) {
			t.Fatalf("duplicate correlation ID admitted: %v", err)
		}
		if _, err := jsonv2.Marshal(message); !errors.Is(err, chat.ErrInvalidMessage) {
			t.Fatalf("encoded duplicate correlation ID: %v", err)
		}
		message.Parts[0] = chat.Part{Kind: message.Parts[0].Kind}
		if _, err := jsonv2.Marshal(message); !errors.Is(err, chat.ErrInvalidPart) || !errors.Is(err, chat.ErrInvalidMessage) {
			t.Fatalf("missing payload before another tool part: %v", err)
		}
	}
}
