package rerank

import (
	"fmt"
	"testing"

	corererank "github.com/Tangerg/scope/core/rerank"
)

// The error.type values are a public contract for label filters, so each is
// written out rather than taken from the constants that produce it.
func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for cause, want := range map[error]string{
		corererank.ErrInvalidRequest:  "rerank.invalid_request",
		corererank.ErrInvalidOptions:  "rerank.invalid_options",
		corererank.ErrInvalidResponse: "rerank.invalid_response",
	} {
		if got := errorTypeAttribute(fmt.Errorf("provider: %w", cause)).Value.AsString(); got != want {
			t.Errorf("%v: error.type = %q, want %q", cause, got, want)
		}
	}
}
