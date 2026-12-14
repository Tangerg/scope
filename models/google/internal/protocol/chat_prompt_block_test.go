package protocol

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/invocation"
)

// Gemini returns no candidates only when the prompt itself was refused, and it
// puts the reason in promptFeedback. Counting candidates first would report a
// documented refusal as a response-shape complaint.
func TestMapResponseReportsBlockedPrompt(t *testing.T) {
	t.Parallel()

	for _, sample := range []struct {
		name     string
		feedback *genai.GenerateContentResponsePromptFeedback
		want     string
	}{
		{
			name: "reason only",
			feedback: &genai.GenerateContentResponsePromptFeedback{
				BlockReason: genai.BlockedReasonSafety,
			},
			want: "google: prompt blocked (SAFETY)",
		},
		{
			name: "reason and message",
			feedback: &genai.GenerateContentResponsePromptFeedback{
				BlockReason:        genai.BlockedReasonProhibitedContent,
				BlockReasonMessage: "the prompt names a prohibited topic",
			},
			want: "google: prompt blocked (PROHIBITED_CONTENT): the prompt names a prohibited topic",
		},
	} {
		t.Run(sample.name, func(t *testing.T) {
			response := &genai.GenerateContentResponse{PromptFeedback: sample.feedback}

			_, err := newProtocolResponseMapper("google").mapDelta("model", response)
			failure, ok := errors.AsType[*invocation.Failure](err)
			if !ok || failure.Kind != invocation.FailureFailed || failure.Cause.Error() != sample.want {
				t.Fatalf("mapDelta() = %v, want %q", err, sample.want)
			}
		})
	}
}

// An unset or unspecified block reason is not a refusal, so the candidate list
// still decides the outcome.
func TestMapResponseIgnoresUnspecifiedBlockReason(t *testing.T) {
	t.Parallel()

	for _, feedback := range []*genai.GenerateContentResponsePromptFeedback{
		nil,
		{},
		{BlockReason: genai.BlockedReasonUnspecified},
		{SafetyRatings: []*genai.SafetyRating{{Category: genai.HarmCategoryHarassment}}},
	} {
		response := &genai.GenerateContentResponse{PromptFeedback: feedback}
		_, err := aggregateProtocolResponse(t, "google", response)
		if err == nil || strings.Contains(err.Error(), "prompt blocked") {
			t.Fatalf("mapResponse() = %v, want missing terminal response", err)
		}
	}
}
