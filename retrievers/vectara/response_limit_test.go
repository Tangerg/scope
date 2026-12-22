package vectara

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSendJSONRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte("oversized"))
	}))
	t.Cleanup(server.Close)

	store := &Corpus{endpoint: server.URL, httpClient: server.Client(), maxResponseBytes: 4}
	_, err := store.sendJSON(t.Context(), http.MethodGet, "/", nil, http.StatusOK)
	if limit, ok := errors.AsType[*http.MaxBytesError](err); !ok || limit.Limit != 4 {
		t.Fatalf("sendJSON error = %v", err)
	}
}
