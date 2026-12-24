package replicate_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
)

func TestSubmissionOwnsCompleteFailureEvidence(t *testing.T) {
	for _, status := range []string{"failed", "canceled", "aborted"} {
		t.Run(status, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"prediction","status":"` + status + `","error":"provider verdict"}`))
			}))
			t.Cleanup(server.Close)
			model := newAbortTestModel(t, server)
			_, err := model.Call(t.Context(), &image.Request{Prompt: "tree"})
			if invocation.ClassifyFailure(err) != invocation.FailureFailed || !strings.Contains(err.Error(), "provider verdict") || calls != 1 {
				t.Fatalf("submission verdict error=%v calls=%d", err, calls)
			}
		})
	}
}

func TestCanceledBeforeSubmissionDoesNotExecute(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(http.StatusBadRequest) }))
	t.Cleanup(server.Close)
	model := newAbortTestModel(t, server)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := model.Call(ctx, &image.Request{Prompt: "tree"})
	if invocation.ClassifyFailure(err) != invocation.FailureNotExecuted || calls != 0 {
		t.Fatalf("error=%v calls=%d", err, calls)
	}
}
