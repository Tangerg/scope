package image

import (
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/image"
)

func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for cause, want := range map[error]string{
		image.ErrInvalidRequest:  "image.invalid_request",
		image.ErrInvalidOptions:  "image.invalid_options",
		image.ErrInvalidResponse: "image.invalid_response",
	} {
		if got := errorTypeAttribute(fmt.Errorf("provider: %w", cause)).Value.AsString(); got != want {
			t.Errorf("%v: error.type = %q, want %q", cause, got, want)
		}
	}
}
