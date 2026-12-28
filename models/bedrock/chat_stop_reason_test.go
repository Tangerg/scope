package bedrock

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"

	"github.com/Tangerg/scope/core/chat"
)

func TestStopReasonClassifiesEveryTruncationAsLength(t *testing.T) {
	t.Parallel()

	for _, sample := range []struct {
		reason types.StopReason
		want   chat.FinishReason
	}{
		{reason: types.StopReasonEndTurn, want: chat.FinishReasonStop},
		{reason: types.StopReasonStopSequence, want: chat.FinishReasonStop},
		{reason: types.StopReasonMaxTokens, want: chat.FinishReasonLength},
		{reason: types.StopReasonModelContextWindowExceeded, want: chat.FinishReasonLength},
		{reason: types.StopReasonToolUse, want: chat.FinishReasonToolCalls},
		{reason: types.StopReasonContentFiltered, want: chat.FinishReasonContentFilter},
		{reason: types.StopReasonGuardrailIntervened, want: chat.FinishReasonContentFilter},
		{reason: types.StopReasonMalformedModelOutput, want: chat.FinishReasonOther},
		{reason: types.StopReasonMalformedToolUse, want: chat.FinishReasonOther},
	} {
		t.Run(string(sample.reason), func(t *testing.T) {
			if got := mapProtocolStopReason(sample.reason); got != sample.want {
				t.Fatalf("mapProtocolStopReason(%q) = %q, want %q",
					sample.reason, got, sample.want)
			}
		})
	}
}

func TestStopReasonCoversTheDocumentedEnum(t *testing.T) {
	t.Parallel()

	for _, reason := range types.StopReason("").Values() {
		if got := mapProtocolStopReason(reason); !got.Valid() {
			t.Fatalf("mapProtocolStopReason(%q) = %q, which Core rejects", reason, got)
		}
	}
}
