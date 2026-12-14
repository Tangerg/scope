package image

import (
	"fmt"
	"testing"

	coreimage "github.com/Tangerg/scope/core/image"
)

// The error.type values are a public contract for label filters, so each is
// written out rather than taken from the constants that produce it.
func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for cause, want := range map[error]string{
		coreimage.ErrInvalidRequest:  "image.invalid_request",
		coreimage.ErrInvalidOptions:  "image.invalid_options",
		coreimage.ErrInvalidResponse: "image.invalid_response",
	} {
		if got := errorTypeAttribute(fmt.Errorf("provider: %w", cause)).Value.AsString(); got != want {
			t.Errorf("%v: error.type = %q, want %q", cause, got, want)
		}
	}
}
