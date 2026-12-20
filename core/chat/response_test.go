package chat_test

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"testing"

	"github.com/Tangerg/scope/core/chat"
)

func assistantReply(text string) *chat.Message {
	return new(chat.NewAssistantMessage(chat.NewTextPart(text)))
}

func TestMessageText(t *testing.T) {
	message := chat.NewAssistantMessage(
		chat.NewTextPart("hello "),
		chat.NewReasoningPart("hidden", nil),
		chat.NewTextPart("world"),
	)
	if got := message.Text(); got != "hello world" {
		t.Fatalf("Text = %q, want hello world", got)
	}
	var nilMessage *chat.Message
	if nilMessage.Text() != "" {
		t.Fatal("nil Message.Text must be empty")
	}
}

func TestNewResponseRequiresATerminalGeneration(t *testing.T) {
	message := assistantReply("answer")
	response, err := chat.NewResponse(message, chat.FinishReasonStop, nil)
	if err != nil || response.Text() != "answer" || response.FinishReason != chat.FinishReasonStop {
		t.Fatalf("response = %#v, %v", response, err)
	}
	if _, err := chat.NewResponse(message, "future", nil); !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("invalid finish reason error = %v", err)
	}
	for _, reason := range []chat.FinishReason{chat.FinishReasonStop, chat.FinishReasonRefusal} {
		terminal, err := chat.NewResponse(nil, reason, nil)
		if err != nil || terminal.Message != nil || terminal.Text() != "" {
			t.Fatalf("response without portable content = %+v, %v", terminal, err)
		}
		raw, err := jsonv2.Marshal(terminal)
		if err != nil {
			t.Fatal(err)
		}
		var decoded chat.Response
		if err := jsonv2.Unmarshal(raw, &decoded); err != nil || !reflect.DeepEqual(&decoded, terminal) {
			t.Fatalf("round trip %s: %+v, %v", raw, decoded, err)
		}
	}
}

func TestResponseCloneOwnsNestedProtocolValues(t *testing.T) {
	reasoningTokens := int64(2)
	response, err := chat.NewResponse(assistantReply("original"), chat.FinishReasonStop, &chat.ResponseMetadata{
		Model: "model",
		Usage: &chat.Usage{OutputTokens: 2, ReasoningTokens: &reasoningTokens},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Metadata.Extra.Set("test/value", map[string]int{"count": 1}); err != nil {
		t.Fatal(err)
	}

	cloned := response.Clone()
	cloned.Metadata.Model = "mutated"
	cloned.Message.Parts[0].Text = "mutated"
	*cloned.Metadata.Usage.ReasoningTokens = 9
	cloned.Metadata.Extra.Delete("test/value")

	if response.Metadata.Model != "model" ||
		response.Text() != "original" ||
		*response.Metadata.Usage.ReasoningTokens != 2 ||
		string(response.Metadata.Extra.Raw("test/value")) != `{"count":1}` {
		t.Fatalf("mutating clone changed source response: %#v", response)
	}
	var nilResponse *chat.Response
	if nilResponse.Clone() != nil {
		t.Fatal("nil Response.Clone returned a non-nil value")
	}
}

func TestResponseZeroAndNilHelpers(t *testing.T) {
	response := &chat.Response{}
	if response.Message != nil || response.FinishReason != "" || response.Text() != "" {
		t.Fatal("empty response helpers must be nil/empty")
	}
	if _, err := jsonv2.Marshal(response); !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("zero Response marshal error = %v, want ErrInvalidResponse", err)
	}
	var nilResponse *chat.Response
	if nilResponse.Text() != "" {
		t.Fatal("nil response text must be empty")
	}
}

func TestResponseValidateRejectsInvalidValues(t *testing.T) {
	invalidUsage := chat.Usage{InputTokens: -1}
	tests := []struct {
		name     string
		response *chat.Response
		also     error
	}{
		{name: "nil", response: nil},
		{name: "empty", response: &chat.Response{}},
		{name: "ID whitespace", response: &chat.Response{Message: assistantReply("x"), FinishReason: chat.FinishReasonStop, Metadata: &chat.ResponseMetadata{ID: " id"}}},
		{name: "model whitespace", response: &chat.Response{Message: assistantReply("x"), FinishReason: chat.FinishReasonStop, Metadata: &chat.ResponseMetadata{Model: "model "}}},
		{name: "missing finish", response: &chat.Response{Message: assistantReply("x")}},
		{name: "unknown finish", response: &chat.Response{FinishReason: "future"}},
		{name: "user message", response: &chat.Response{Message: new(chat.NewUserMessage(chat.NewTextPart("hello"))), FinishReason: chat.FinishReasonStop}},
		{name: "invalid message", response: &chat.Response{Message: &chat.Message{Role: chat.RoleAssistant}, FinishReason: chat.FinishReasonStop}, also: chat.ErrInvalidMessage},
		{name: "invalid usage", response: &chat.Response{Message: assistantReply("x"), FinishReason: chat.FinishReasonStop, Metadata: &chat.ResponseMetadata{Usage: &invalidUsage}}, also: chat.ErrInvalidUsage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			errs := []error{tt.response.Validate()}
			if tt.response != nil {
				_, err := jsonv2.Marshal(tt.response)
				errs = append(errs, err)
			}
			for _, err := range errs {
				if !errors.Is(err, chat.ErrInvalidResponse) {
					t.Fatalf("error = %v, want ErrInvalidResponse", err)
				}
				if tt.also != nil && !errors.Is(err, tt.also) {
					t.Fatalf("error = %v, also want %v", err, tt.also)
				}
			}
		})
	}
}

func TestResponseJSONRoundTrip(t *testing.T) {
	reasoning := int64(4)
	cacheRead := int64(3)
	response, err := chat.NewResponse(assistantReply("hello"), chat.FinishReasonStop, &chat.ResponseMetadata{
		ID:    "response-1",
		Model: "model",
		Usage: &chat.Usage{InputTokens: 10, OutputTokens: 6, ReasoningTokens: &reasoning, CacheReadInputTokens: &cacheRead},
	})
	if err != nil {
		t.Fatal(err)
	}
	if setErr := response.Metadata.Extra.Set("openai/system_fingerprint", "fp-1"); setErr != nil {
		t.Fatal(setErr)
	}
	encoded, err := jsonv2.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var got chat.Response
	if err := jsonv2.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, *response) {
		t.Fatalf("round trip = %#v, want %#v", got, *response)
	}
}

func TestResponseUnmarshalIsAtomic(t *testing.T) {
	response := &chat.Response{Message: assistantReply("keep"), FinishReason: chat.FinishReasonStop, Metadata: &chat.ResponseMetadata{ID: "keep"}}
	before := response.Clone()
	for _, raw := range []string{
		`{"finish_reason":"future"}`,
		`{"message":{"role":"assistant"},"finish_reason":"stop"}`,
		`{"finish_reason":"stop","metadata":{"usage":{"input_tokens":-1}}}`,
		`{"output":{"finish_reason":"stop"}}`,
		`{"finish_reason":"stop","output":{"finish_reason":"stop"}}`,
	} {
		if err := jsonv2.Unmarshal([]byte(raw), response); !errors.Is(err, chat.ErrInvalidResponse) {
			t.Fatalf("decode %s = %v", raw, err)
		}
		if !reflect.DeepEqual(response, before) {
			t.Fatalf("rejected %s changed the response: %+v", raw, response)
		}
	}
}

func TestResponseMetadataDistinguishesMissingAndZeroUsage(t *testing.T) {
	for _, test := range []struct {
		wire  string
		known bool
	}{
		{`{"id":"response"}`, false}, {`{"id":"response","usage":{}}`, true},
	} {
		var metadata chat.ResponseMetadata
		if err := jsonv2.Unmarshal([]byte(test.wire), &metadata); err != nil {
			t.Fatal(err)
		}
		if (metadata.Usage != nil) != test.known {
			t.Fatalf("usage presence in %s = %+v", test.wire, metadata.Usage)
		}
		encoded, err := jsonv2.Marshal(metadata)
		if err != nil {
			t.Fatal(err)
		}
		if string(encoded) != test.wire {
			t.Fatalf("round trip = %s, want %s", encoded, test.wire)
		}
	}
}

func TestResponseMetadataNativeFinishReasonSurvivesStreamingAndRejectsUntrimmedText(t *testing.T) {
	var accumulator chat.ResponseAccumulator
	for _, delta := range []*chat.ResponseDelta{
		{Metadata: &chat.ResponseMetadata{NativeFinishReason: "end_turn"}},
		{Metadata: &chat.ResponseMetadata{ID: "response"}, FinishReason: chat.FinishReasonStop},
	} {
		if err := accumulator.Add(delta); err != nil {
			t.Fatal(err)
		}
	}
	response, err := accumulator.Response()
	if err != nil || response.Metadata.NativeFinishReason != "end_turn" {
		t.Fatalf("accumulated response = %+v, %v", response, err)
	}
	for _, native := range []string{" end_turn", "\xff"} {
		invalid := &chat.Response{Message: assistantReply("answer"), FinishReason: chat.FinishReasonStop, Metadata: &chat.ResponseMetadata{NativeFinishReason: native}}
		if err := invalid.Validate(); !errors.Is(err, chat.ErrInvalidResponse) {
			t.Fatalf("native finish reason %q error = %v", native, err)
		}
	}
}
