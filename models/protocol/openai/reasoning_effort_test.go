package openai

import (
	"errors"
	"testing"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
)

func TestChatMapsCoreReasoningEffort(t *testing.T) {
	request := validReasoningRequest(t, "adaptive")
	model := &ChatCompletions{
		api:      &api{},
		defaults: corechat.Options{Model: "gpt-5"},
		dialect:  chatDialect{DialectConfig: DialectConfig{Provider: "openai", TokenLimitField: TokenLimitMaxCompletionTokens}},
	}
	params, err := model.buildRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	if params.ReasoningEffort != "adaptive" {
		t.Fatalf("reasoning_effort = %q", params.ReasoningEffort)
	}

	if err := request.Options.Extensions.Set(RequestExtensionKey, map[string]any{"reasoning_effort": "low"}); err != nil {
		t.Fatal(err)
	}
	if _, err := model.buildRequest(request); err == nil || !errors.Is(err, metadata.ErrCoreOwnedField) {
		t.Fatalf("duplicate owner error = %v", err)
	}
}

func TestResponsesMapsCoreReasoningEffortAndTokenProjection(t *testing.T) {
	request := validReasoningRequest(t, "adaptive")
	model := &Responses{api: &api{}, defaults: corechat.Options{Model: "gpt-5"}, dialect: ResponsesDialect{Provider: "openai"}}
	params, _, err := model.buildResponsesRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	if params.Reasoning.Effort != "adaptive" {
		t.Fatalf("reasoning.effort = %q", params.Reasoning.Effort)
	}
	projected := projectResponsesInputTokenCount(params)
	if projected.Reasoning.Effort != "adaptive" {
		t.Fatalf("projected reasoning.effort = %q", projected.Reasoning.Effort)
	}
	if err := request.Options.Extensions.Set(ResponsesRequestExtensionKey, map[string]any{
		"reasoning": map[string]any{"effort": "low"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := model.buildResponsesRequest(request); err == nil || !errors.Is(err, metadata.ErrCoreOwnedField) {
		t.Fatalf("duplicate owner error = %v", err)
	}
}

func validReasoningRequest(t *testing.T, effort corechat.ReasoningEffort) *corechat.Request {
	t.Helper()
	request, err := corechat.NewRequest(corechat.NewUserMessage(corechat.NewTextPart("hello")))
	if err != nil {
		t.Fatal(err)
	}
	request.Options.ReasoningEffort = effort
	return request
}
