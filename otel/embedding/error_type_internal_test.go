package embedding

import (
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/embedding"
)

func TestErrorTypeAttributeKeepsItsPublishedLabels(t *testing.T) {
	for cause, want := range map[error]string{
		embedding.ErrInvalidRequest:  "embedding.invalid_request",
		embedding.ErrInvalidOptions:  "embedding.invalid_options",
		embedding.ErrInvalidResponse: "embedding.invalid_response",
	} {
		if got := errorTypeAttribute(fmt.Errorf("provider: %w", cause)).Value.AsString(); got != want {
			t.Errorf("%v: error.type = %q, want %q", cause, got, want)
		}
	}
}
