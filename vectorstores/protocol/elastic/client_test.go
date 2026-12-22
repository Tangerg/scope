package elastic

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type failingBody struct {
	io.Reader
	cause  error
	closed bool
}

func (f *failingBody) Close() error { f.closed = true; return f.cause }

type bodyClient struct{ body *failingBody }

func (b bodyClient) Perform(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: b.body}, nil
}

func TestNativeBodyOwnershipAndBounds(t *testing.T) {
	cause := errors.New("close failed")
	body := &failingBody{Reader: strings.NewReader(`{}`), cause: cause}
	mapping := call{method: http.MethodGet, path: "/documents/_mapping"}
	reader := &client{perform: bodyClient{body: body}.Perform, maxResponseBytes: 16}
	if _, readErr := reader.read(t.Context(), mapping); !errors.Is(readErr, cause) || !body.closed {
		t.Fatalf("close failure disappeared: %v", readErr)
	}
	body = &failingBody{Reader: strings.NewReader(strings.Repeat("x", 17))}
	reader = &client{perform: bodyClient{body: body}.Perform, maxResponseBytes: 16}
	raw, err := reader.read(t.Context(), mapping)
	if limit, ok := errors.AsType[*http.MaxBytesError](err); !ok || limit.Limit != 16 || len(raw) != 16 || !body.closed {
		t.Fatalf("response bound failed: %s, %v", raw, err)
	}
}
