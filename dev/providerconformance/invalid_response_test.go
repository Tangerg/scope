package providerconformance_test

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/moderation"
	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/core/transcription"
)

func TestUndecodableAnswersAreInvalidResponses(t *testing.T) {
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	calls := make(map[string]func(*http.Client) error)
	for _, binding := range invocationBoundaryBindings(t) {
		calls["boundary/"+binding.name] = func(client *http.Client) error { return binding.create(client)(t.Context(), false) }
	}
	for _, provider := range modelOriginCalls() {
		calls["origin/"+provider.name] = func(client *http.Client) error {
			return provider.call(t.Context(), "https://api.scope.test", client)
		}
	}
	for _, sample := range boundedJSONCalls() {
		calls["budget/"+sample.name] = func(client *http.Client) error { return sample.call(t.Context(), client) }
	}
	for _, name := range []string{
		"origin/openai", "origin/anthropic", "budget/google token count", "budget/anthropic token count", "boundary/anthropic-input-token-count",
		// Bedrock sends a chat answer in an AWS event stream, whose framing
		// fails before there is an answer to decode.
		"boundary/bedrock-chat",
	} {
		if _, exists := calls[name]; !exists {
			t.Fatalf("%s is no longer a call to exempt", name)
		}
		delete(calls, name)
	}
	invalid := []error{
		chat.ErrInvalidResponse, embedding.ErrInvalidResponse, image.ErrInvalidResponse, moderation.ErrInvalidResponse,
		rerank.ErrInvalidResponse, speech.ErrInvalidResponse, transcription.ErrInvalidResponse,
	}
	// The OpenAI and Anthropic SDKs return the same error for an event that
	// they cannot decode and for a read that failed.
	sdkStreams := []string{
		"boundary/openai-chat-completions", "boundary/openai-responses", "boundary/anthropic-messages",
		"origin/xiaomi", "origin/openrouter messages",
	}
	// These two upload the audio first. Without a URL they create no job.
	uploads := []string{"origin/assemblyai", "origin/gladia"}
	for name, call := range calls {
		want := invocation.FailureUnknown
		if slices.Contains(uploads, name) {
			want = invocation.FailureFailed
		}
		for _, answer := range []struct{ contentType, body string }{
			{"application/json", ""},
			{"application/json", "null"},
			{"application/json", "{"},
			{"application/json", "[]"},
			{"application/json", `"answer"`},
			{"text/event-stream", "data: {\n\n"},
			{"text/event-stream", "data: []\n\n"},
		} {
			if answer.contentType == "text/event-stream" && slices.Contains(sdkStreams, name) {
				continue
			}
			t.Run(name+"/"+answer.contentType+"/"+answer.body, func(t *testing.T) {
				err := call(&http.Client{Transport: invocationBoundaryTransport(func(request *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {answer.contentType}}, Body: io.NopCloser(strings.NewReader(answer.body)), Request: request}, nil
				})})
				classes := slices.DeleteFunc(slices.Clone(invalid), func(class error) bool { return !errors.Is(err, class) })
				if len(classes) != 1 || invocation.ClassifyFailure(err) != want {
					t.Fatalf("classes=%v execution=%s error=%v", classes, invocation.ClassifyFailure(err), err)
				}
			})
		}
	}
}
