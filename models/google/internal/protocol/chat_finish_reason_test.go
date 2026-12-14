package protocol

import (
	"testing"

	"google.golang.org/genai"

	corechat "github.com/Tangerg/scope/core/chat"
)

// Each native finish reason maps to the Core reason a caller acts on:
// content-filter means policy withheld output, length means continue, and other
// means nothing portable is known. The rows follow the SDK's generated value
// descriptions: LANGUAGE is a capability limit, not a policy stop; OTHER and
// IMAGE_OTHER are unspecified; the malformed, missing-signature, and tool-count
// reasons are generation faults; ESCALATION, PUP_LIMITED_DISABLED, and
// MODEL_ARMOR are policy stops that Other must not hide.
func TestNormalizeFinishReasonCoversTheSDKEnum(t *testing.T) {
	t.Parallel()

	tests := []struct {
		reason genai.FinishReason
		want   corechat.FinishReason
	}{
		{reason: "", want: ""},
		{reason: genai.FinishReasonUnspecified, want: ""},
		{reason: genai.FinishReasonStop, want: corechat.FinishReasonStop},
		{reason: genai.FinishReasonMaxTokens, want: corechat.FinishReasonLength},
		{reason: genai.FinishReasonContinuation, want: corechat.FinishReasonLength},

		{reason: genai.FinishReasonSafety, want: corechat.FinishReasonContentFilter},
		{reason: genai.FinishReasonRecitation, want: corechat.FinishReasonContentFilter},
		{reason: genai.FinishReasonBlocklist, want: corechat.FinishReasonContentFilter},
		{reason: genai.FinishReasonProhibitedContent, want: corechat.FinishReasonContentFilter},
		{reason: genai.FinishReasonSPII, want: corechat.FinishReasonContentFilter},
		{reason: genai.FinishReasonImageSafety, want: corechat.FinishReasonContentFilter},
		{reason: genai.FinishReasonImageProhibitedContent, want: corechat.FinishReasonContentFilter},
		{reason: genai.FinishReasonImageRecitation, want: corechat.FinishReasonContentFilter},
		{reason: genai.FinishReasonEscalation, want: corechat.FinishReasonContentFilter},
		{reason: genai.FinishReasonPupLimitedDisabled, want: corechat.FinishReasonContentFilter},
		{reason: genai.FinishReasonModelArmor, want: corechat.FinishReasonContentFilter},

		{reason: genai.FinishReasonLanguage, want: corechat.FinishReasonOther},
		{reason: genai.FinishReasonOther, want: corechat.FinishReasonOther},
		{reason: genai.FinishReasonImageOther, want: corechat.FinishReasonOther},
		{reason: genai.FinishReasonNoImage, want: corechat.FinishReasonOther},
		{reason: genai.FinishReasonMalformedFunctionCall, want: corechat.FinishReasonOther},
		{reason: genai.FinishReasonUnexpectedToolCall, want: corechat.FinishReasonOther},
		{reason: genai.FinishReasonTooManyToolCalls, want: corechat.FinishReasonOther},
		{reason: genai.FinishReasonMissingThoughtSignature, want: corechat.FinishReasonOther},
		{reason: genai.FinishReasonMalformedResponse, want: corechat.FinishReasonOther},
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

// STOP is the one reason whose meaning depends on what the candidate carried:
// Gemini reports a tool call as an ordinary stop, so the accumulated parts are
// what distinguish "the model answered" from "the model wants a tool run". A
// caller that reads Stop here hands the user a reply and never runs the tool.
func TestNormalizeFinishReasonReadsAToolCallOutOfStop(t *testing.T) {
	t.Parallel()

	if got := normalizeProtocolFinishReason(genai.FinishReasonStop, true); got != corechat.FinishReasonToolCalls {
		t.Fatalf("normalizeProtocolFinishReason(STOP, hasToolCalls) = %q, want %q", got, corechat.FinishReasonToolCalls)
	}
	// Only STOP is reinterpreted; a truncated output is still truncated even
	// when the fragment happens to contain a tool call.
	if got := normalizeProtocolFinishReason(genai.FinishReasonMaxTokens, true); got != corechat.FinishReasonLength {
		t.Fatalf("normalizeProtocolFinishReason(MAX_TOKENS, hasToolCalls) = %q, want %q", got, corechat.FinishReasonLength)
	}
}
