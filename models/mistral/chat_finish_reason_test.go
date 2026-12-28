package mistral

import (
	"testing"

	"github.com/Tangerg/scope/core/chat"
)

func TestFinishReasonCoversEveryDocumentedValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		raw  finishReason
		want chat.FinishReason
	}{
		{raw: "", want: ""},
		{raw: finishReasonStop, want: chat.FinishReasonStop},
		{raw: finishReasonLength, want: chat.FinishReasonLength},
		{raw: finishReasonModelLength, want: chat.FinishReasonLength},
		{raw: finishReasonToolCalls, want: chat.FinishReasonToolCalls},
		{raw: finishReasonError, want: chat.FinishReasonOther},
	}

	for _, test := range tests {
		t.Run(string(test.raw), func(t *testing.T) {
			if got := test.raw.normalized(); got != test.want {
				t.Fatalf("finishReason(%q).normalized() = %q, want %q", test.raw, got, test.want)
			}
		})
	}
}
