package rerank

import (
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/rerank"
)

func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for cause, want := range map[error]string{
		rerank.ErrInvalidRequest:  "rerank.invalid_request",
		rerank.ErrInvalidOptions:  "rerank.invalid_options",
		rerank.ErrInvalidResponse: "rerank.invalid_response",
	} {
		if got := errorTypeAttribute(fmt.Errorf("provider: %w", cause)).Value.AsString(); got != want {
			t.Errorf("%v: error.type = %q, want %q", cause, got, want)
		}
	}
}
