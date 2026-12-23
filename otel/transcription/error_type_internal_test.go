package transcription

import (
	"fmt"
	"testing"

	coretranscription "github.com/Tangerg/scope/core/transcription"
)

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
