package moderation

import (
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/moderation"
)

func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for cause, want := range map[error]string{
		moderation.ErrInvalidRequest:  "moderation.invalid_request",
		moderation.ErrInvalidOptions:  "moderation.invalid_options",
		moderation.ErrInvalidResponse: "moderation.invalid_response",
	} {
		if got := errorTypeAttribute(fmt.Errorf("provider: %w", cause)).Value.AsString(); got != want {
			t.Errorf("%v: error.type = %q, want %q", cause, got, want)
		}
	}
}
