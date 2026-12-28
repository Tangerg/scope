package protocol

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

func TestMapResponseReportsBlockedPrompt(t *testing.T) {
	t.Parallel()

	for name, feedback := range map[string]*genai.GenerateContentResponsePromptFeedback{
		"reason only": {BlockReason: genai.BlockedReasonSafety},
		"reason and message": {
			BlockReason:        genai.BlockedReasonProhibitedContent,
			BlockReasonMessage: "the prompt names a prohibited topic",
		},
	} {
		t.Run(name, func(t *testing.T) {
			response := &genai.GenerateContentResponse{PromptFeedback: feedback}
			_, err := newProtocolResponseMapper("google").mapDelta("model", response)
			if invocation.ClassifyFailure(err) != invocation.FailureFailed || !strings.Contains(err.Error(), string(feedback.BlockReason)) || !strings.Contains(err.Error(), feedback.BlockReasonMessage) {
				t.Fatalf("mapDelta() = %v, want a failure that states %s and %q", err, feedback.BlockReason, feedback.BlockReasonMessage)
			}
		})
	}
}

func TestMapResponseIgnoresUnspecifiedBlockReason(t *testing.T) {
	t.Parallel()

	for _, feedback := range []*genai.GenerateContentResponsePromptFeedback{
		nil,
		{},
		{BlockReason: genai.BlockedReasonUnspecified},
		{SafetyRatings: []*genai.SafetyRating{{Category: genai.HarmCategoryHarassment}}},
	} {
		response := &genai.GenerateContentResponse{PromptFeedback: feedback}
		if _, err := aggregateProtocolResponse(t, "google", response); !errors.Is(err, chat.ErrInvalidResponse) || invocation.ClassifyFailure(err) == invocation.FailureFailed {
			t.Fatalf("response with feedback %+v = %v, want %v and no refusal", feedback, err, chat.ErrInvalidResponse)
		}
	}
}
