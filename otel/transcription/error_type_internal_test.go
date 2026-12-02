package transcription

import (
	"context"
	"errors"
	"fmt"
	"testing"

	coretranscription "github.com/Tangerg/scope/core/transcription"

	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"
)

func TestErrorTypeAttributeStaysLowCardinality(t *testing.T) {
	cases := map[string]struct {
		err  error
		want string
	}{
		"canceled": {
			err:  fmt.Errorf("provider: %w", context.Canceled),
			want: "context.canceled",
		},
		"deadline exceeded": {
			err:  fmt.Errorf("provider: %w", context.DeadlineExceeded),
			want: "context.deadline_exceeded",
		},
		"invalid request": {
			err:  fmt.Errorf("provider: %w", coretranscription.ErrInvalidRequest),
			want: "transcription.invalid_request",
		},
		"invalid options": {
			err:  fmt.Errorf("provider: %w", coretranscription.ErrInvalidOptions),
			want: "transcription.invalid_options",
		},
		"invalid response": {
			err:  fmt.Errorf("provider: %w", coretranscription.ErrInvalidResponse),
			want: "transcription.invalid_response",
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			attribute := errorTypeAttribute(testCase.err)
			if attribute.Key != semconv.ErrorTypeKey {
				t.Fatalf("attribute key = %q, want %q", attribute.Key, semconv.ErrorTypeKey)
			}
			if got := attribute.Value.AsString(); got != testCase.want {
				t.Fatalf("error type = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestUnclassifiedErrorsFallBackToTheirType(t *testing.T) {
	attribute := errorTypeAttribute(errors.New("a very specific provider message with an id 12345"))
	if got := attribute.Value.AsString(); got == "a very specific provider message with an id 12345" {
		t.Fatal("the error message became the metric dimension")
	}
}
