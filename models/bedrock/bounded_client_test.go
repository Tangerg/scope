package bedrock

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Tangerg/scope/httpguard"
)

func TestBoundedClientLimitsJSONButNotEventStreams(t *testing.T) {
	const limit = httpguard.DefaultMaxJSONResponseBytes
	for _, test := range []struct {
		path   string
		status int
		limit  bool
	}{
		{"/model/test/invoke", http.StatusOK, true},
		{"/model/test/converse-stream", http.StatusBadRequest, true},
		{"/model/test/converse-stream", http.StatusOK, false},
	} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://bedrock.example.test"+test.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		client := boundedClient{client: oversizedResponseClient{status: test.status}}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		n, readErr := io.Copy(io.Discard, response.Body)
		closeErr := response.Body.Close()
		_, limited := errors.AsType[*http.MaxBytesError](readErr)
		wantBytes := int64(limit)
		if !test.limit {
			wantBytes++
		}
		if closeErr != nil || limited != test.limit || n != wantBytes || !test.limit && readErr != nil {
			t.Fatalf("path=%s status=%d bytes=%d read=%v close=%v", test.path, test.status, n, readErr, closeErr)
		}
	}
}

type oversizedResponseClient struct{ status int }

func (o oversizedResponseClient) Do(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: o.status, Body: io.NopCloser(strings.NewReader(strings.Repeat(" ", httpguard.DefaultMaxJSONResponseBytes+1)))}, nil
}
