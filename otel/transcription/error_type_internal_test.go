package transcription

import (
	"fmt"
	"testing"

	coretranscription "github.com/Tangerg/scope/core/transcription"
)

// The error.type values are a public contract for label filters, so each is
// written out rather than taken from the constants that produce it.
func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for cause, want := range map[error]string{
		coretranscription.ErrInvalidRequest:  "transcription.invalid_request",
		coretranscription.ErrInvalidOptions:  "transcription.invalid_options",
		coretranscription.ErrInvalidResponse: "transcription.invalid_response",
	} {
		if got := errorTypeAttribute(fmt.Errorf("provider: %w", cause)).Value.AsString(); got != want {
			t.Errorf("%v: error.type = %q, want %q", cause, got, want)
		}
	}
}
