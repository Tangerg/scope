package anthropic

import (
	"testing"

	sdkanthropic "github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/Tangerg/scope/core/chat"
)

func TestStopReasonClassifiesEveryTruncationAsLength(t *testing.T) {
	t.Parallel()

	for _, sample := range []struct {
		reason sdkanthropic.StopReason
		want   chat.FinishReason
	}{
		{reason: "", want: ""},
		{reason: sdkanthropic.StopReasonEndTurn, want: chat.FinishReasonStop},
		{reason: sdkanthropic.StopReasonStopSequence, want: chat.FinishReasonStop},
		{reason: sdkanthropic.StopReasonMaxTokens, want: chat.FinishReasonLength},
		{reason: sdkanthropic.StopReasonModelContextWindowExceeded, want: chat.FinishReasonLength},
		{reason: sdkanthropic.StopReasonToolUse, want: chat.FinishReasonToolCalls},
		{reason: sdkanthropic.StopReasonRefusal, want: chat.FinishReasonRefusal},
		{reason: sdkanthropic.StopReasonSchemaEnforcementFailed, want: chat.FinishReasonOther},
		{reason: "invented_by_a_future_model", want: chat.FinishReasonOther},
	} {
		t.Run(string(sample.reason), func(t *testing.T) {
			if got, err := normalizeProtocolStopReason(sample.reason); err != nil || got != sample.want {
				t.Fatalf("normalizeProtocolStopReason(%q) = %q, %v; want %q",
					sample.reason, got, err, sample.want)
			}
		})
	}
}
