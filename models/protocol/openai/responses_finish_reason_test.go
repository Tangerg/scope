package openai

import (
	"testing"

	"github.com/openai/openai-go/v4/responses"

	"github.com/Tangerg/scope/core/chat"
)

func TestResponsesIncompleteReasonsNeverHideTruncation(t *testing.T) {
	for reason, want := range map[string]chat.FinishReason{
		"max_output_tokens": chat.FinishReasonLength,
		"max_messages":      chat.FinishReasonLength,
		"content_filter":    chat.FinishReasonContentFilter,
		"steered":           chat.FinishReasonOther,
	} {
		response := &responses.Response{Status: responses.ResponseStatusIncomplete}
		response.IncompleteDetails.Reason = reason
		got, err := responsesFinishReason(response)
		if err != nil || got != want || responsesNativeFinishReason(response) != reason {
			t.Fatalf("incomplete %q = %q, %v; want %q", reason, got, err, want)
		}
	}
}
