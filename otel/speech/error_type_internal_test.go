package speech

import (
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/speech"
)

func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for cause, want := range map[error]string{
		speech.ErrInvalidRequest:  "speech.invalid_request",
		speech.ErrInvalidOptions:  "speech.invalid_options",
		speech.ErrInvalidResponse: "speech.invalid_response",
		ErrInvalidStreamer:        "otel.speech.invalid_streamer",
	} {
		if got := errorTypeAttribute(fmt.Errorf("provider: %w", cause)).Value.AsString(); got != want {
			t.Errorf("%v: error.type = %q, want %q", cause, got, want)
		}
	}
}
