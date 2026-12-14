package moderation

import (
	"fmt"
	"testing"

	coremoderation "github.com/Tangerg/scope/core/moderation"
)

// The error.type values are a public contract for label filters, so each is
// written out rather than taken from the constants that produce it.
func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for cause, want := range map[error]string{
		coremoderation.ErrInvalidRequest:  "moderation.invalid_request",
		coremoderation.ErrInvalidOptions:  "moderation.invalid_options",
		coremoderation.ErrInvalidResponse: "moderation.invalid_response",
	} {
		if got := errorTypeAttribute(fmt.Errorf("provider: %w", cause)).Value.AsString(); got != want {
			t.Errorf("%v: error.type = %q, want %q", cause, got, want)
		}
	}
}
