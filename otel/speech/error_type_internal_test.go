package speech

import (
	"fmt"
	"testing"

	corespeech "github.com/Tangerg/scope/core/speech"
)

// The error.type values are a public contract for label filters, so each is
// written out rather than taken from the constants that produce it.
func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for cause, want := range map[error]string{
		corespeech.ErrInvalidRequest:  "speech.invalid_request",
		corespeech.ErrInvalidOptions:  "speech.invalid_options",
		corespeech.ErrInvalidResponse: "speech.invalid_response",
		ErrInvalidStreamer:            "otel.speech.invalid_streamer",
	} {
		if got := errorTypeAttribute(fmt.Errorf("provider: %w", cause)).Value.AsString(); got != want {
			t.Errorf("%v: error.type = %q, want %q", cause, got, want)
		}
	}
}
