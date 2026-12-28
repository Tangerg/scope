package protocol

import (
	"testing"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/chat"
)

func TestNormalizeFinishReasonCoversTheSDKEnum(t *testing.T) {
	t.Parallel()

	tests := []struct {
		reason genai.FinishReason
		want   chat.FinishReason
	}{
		{reason: "", want: ""},
		{reason: genai.FinishReasonUnspecified, want: ""},
		{reason: genai.FinishReasonStop, want: chat.FinishReasonStop},
		{reason: genai.FinishReasonMaxTokens, want: chat.FinishReasonLength},
		{reason: genai.FinishReasonContinuation, want: chat.FinishReasonLength},

		{reason: genai.FinishReasonSafety, want: chat.FinishReasonContentFilter},
		{reason: genai.FinishReasonRecitation, want: chat.FinishReasonContentFilter},
		{reason: genai.FinishReasonBlocklist, want: chat.FinishReasonContentFilter},
		{reason: genai.FinishReasonProhibitedContent, want: chat.FinishReasonContentFilter},
		{reason: genai.FinishReasonSPII, want: chat.FinishReasonContentFilter},
		{reason: genai.FinishReasonImageSafety, want: chat.FinishReasonContentFilter},
		{reason: genai.FinishReasonImageProhibitedContent, want: chat.FinishReasonContentFilter},
		{reason: genai.FinishReasonImageRecitation, want: chat.FinishReasonContentFilter},
		{reason: genai.FinishReasonEscalation, want: chat.FinishReasonContentFilter},
		{reason: genai.FinishReasonPupLimitedDisabled, want: chat.FinishReasonContentFilter},
		{reason: genai.FinishReasonModelArmor, want: chat.FinishReasonContentFilter},

		{reason: genai.FinishReasonLanguage, want: chat.FinishReasonOther},
		{reason: genai.FinishReasonOther, want: chat.FinishReasonOther},
		{reason: genai.FinishReasonImageOther, want: chat.FinishReasonOther},
		{reason: genai.FinishReasonNoImage, want: chat.FinishReasonOther},
		{reason: genai.FinishReasonMalformedFunctionCall, want: chat.FinishReasonOther},
		{reason: genai.FinishReasonUnexpectedToolCall, want: chat.FinishReasonOther},
		{reason: genai.FinishReasonTooManyToolCalls, want: chat.FinishReasonOther},
		{reason: genai.FinishReasonMissingThoughtSignature, want: chat.FinishReasonOther},
		{reason: genai.FinishReasonMalformedResponse, want: chat.FinishReasonOther},
	}

	for _, test := range tests {
		t.Run(string(test.reason), func(t *testing.T) {
			t.Parallel()

			if got := normalizeProtocolFinishReason(test.reason, false); got != test.want {
				t.Fatalf("normalizeProtocolFinishReason(%q) = %q, want %q", test.reason, got, test.want)
			}
		})
	}
}

func TestNormalizeFinishReasonReadsAToolCallOutOfStop(t *testing.T) {
	t.Parallel()

	if got := normalizeProtocolFinishReason(genai.FinishReasonStop, true); got != chat.FinishReasonToolCalls {
		t.Fatalf("normalizeProtocolFinishReason(STOP, hasToolCalls) = %q, want %q", got, chat.FinishReasonToolCalls)
	}
	if got := normalizeProtocolFinishReason(genai.FinishReasonMaxTokens, true); got != chat.FinishReasonLength {
		t.Fatalf("normalizeProtocolFinishReason(MAX_TOKENS, hasToolCalls) = %q, want %q", got, chat.FinishReasonLength)
	}
}
