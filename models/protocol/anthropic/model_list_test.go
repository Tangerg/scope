package anthropic_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/httpguard"
	anthropicprotocol "github.com/Tangerg/scope/models/protocol/anthropic"
)

func TestListModelsUsesTheBoundProvider(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.Method != http.MethodGet || request.URL.Path != "/proxy/prefix/v1/models" {
			t.Errorf("request = %s %s", request.Method, request.URL)
		}
		if got := request.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authentication = %q", got)
		}
		if got := request.Header.Values("X-Provider-Binding"); !slices.Equal(got, []string{"first", "second"}) {
			t.Errorf("binding header = %q", got)
		}
		if got := request.Header.Get("Anthropic-Version"); got != "2026-10-21" {
			t.Errorf("version = %q", got)
		}
		if got := request.URL.Query().Get("limit"); got != "3" {
			t.Errorf("page limit = %q", got)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"data":[{"id":"model-b"},{"id":"model-a"},{"id":"model-b"}],"has_more":false}`)
	}))
	defer server.Close()
	model, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{
		APIKey: "test-key", BaseURL: server.URL + "/proxy/prefix", HTTPClient: server.Client(),
		Headers: http.Header{"X-Provider-Binding": {"first", "second"}},
	}, testMessagesDialect(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("construction performed HTTP I/O")
	}
	ids, err := model.ListModels(t.Context(), 3, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"model-b", "model-a", "model-b"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("IDs = %v; want %v", ids, want)
	}
	if calls.Load() != 1 {
		t.Errorf("HTTP calls = %d; want 1", calls.Load())
	}
}

func TestListModelsRejectsIncompleteOrMalformedResponses(t *testing.T) {
	for name, body := range map[string]string{
		"invalid JSON":         "{",
		"trailing JSON":        `{"data":[{"id":"first"},{"id":"second"}],"has_more":false} {}`,
		"invalid UTF-8":        "{\"data\":[{\"id\":\"\xff\"}],\"has_more\":false}",
		"duplicate field":      `{"data":[],"data":[],"has_more":false}`,
		"null response":        `null`,
		"missing data":         `{"other":[],"has_more":false}`,
		"null data":            `{"data":null,"has_more":false}`,
		"object data":          `{"data":{},"has_more":false}`,
		"invalid ID type":      `{"data":[{"id":12}],"has_more":false}`,
		"empty ID":             `{"data":[{"id":""}],"has_more":false}`,
		"missing ID":           `{"data":[{}],"has_more":false}`,
		"missing completion":   `{"data":[]}`,
		"invalid completion":   `{"data":[],"has_more":"false"}`,
		"missing cursor":       `{"data":[{"id":"one"}],"has_more":true}`,
		"empty page with more": `{"data":[],"has_more":true,"last_id":"one"}`,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(writer, body)
			}))
			defer server.Close()
			model, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{APIKey: "test-key", BaseURL: server.URL, HTTPClient: server.Client()}, testMessagesDialect())
			if err != nil {
				t.Fatal(err)
			}
			ids, err := model.ListModels(t.Context(), 10, 4096)
			if err == nil || ids != nil {
				t.Fatalf("IDs = %v, error = %v; want nil IDs and an error", ids, err)
			}
		})
	}
}

func TestListModelsEnforcesBudgets(t *testing.T) {
	const body = `{"data":[{"id":"first"},{"id":"second"}],"has_more":false}`
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, body)
	}))
	defer server.Close()
	model, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{APIKey: "test-key", BaseURL: server.URL, HTTPClient: server.Client()}, testMessagesDialect())
	if err != nil {
		t.Fatal(err)
	}
	for _, limits := range []struct {
		models int
		bytes  int64
	}{{0, 1}, {-1, 1}, {1, 0}, {1, -1}} {
		if ids, limitErr := model.ListModels(t.Context(), limits.models, limits.bytes); limitErr == nil || ids != nil {
			t.Fatalf("invalid budgets returned IDs %v, error %v", ids, limitErr)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid budgets performed HTTP I/O")
	}
	ids, err := model.ListModels(t.Context(), 2, int64(len(body)))
	if err != nil || !reflect.DeepEqual(ids, []string{"first", "second"}) {
		t.Fatalf("exact budgets: IDs = %v, error = %v", ids, err)
	}
	ids, err = model.ListModels(t.Context(), 2, int64(len(body)-1))
	if _, ok := errors.AsType[*http.MaxBytesError](err); !ok || ids != nil {
		t.Fatalf("byte limit: IDs = %v, error = %v", ids, err)
	}
	ids, err = model.ListModels(t.Context(), 1, int64(len(body)))
	if err == nil || ids != nil {
		t.Fatalf("model limit: IDs = %v, error = %v", ids, err)
	}
}

func TestListModelsPreservesHTTPFailuresWithoutRetry(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				writer.Header().Set("Content-Type", "application/json")
				writer.Header().Set("Retry-After", "60")
				writer.WriteHeader(status)
				_, _ = io.WriteString(writer, `{"error":{"type":"upstream_error","message":"unavailable"}}`)
			}))
			defer server.Close()
			model, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{APIKey: "test-key", BaseURL: server.URL, HTTPClient: server.Client()}, testMessagesDialect())
			if err != nil {
				t.Fatal(err)
			}
			ids, err := model.ListModels(t.Context(), 10, 4096)
			failure, ok := errors.AsType[*httpguard.ResponseError](err)
			if !ok || failure.HTTPStatus() != status || failure.HTTPHeader().Get("Retry-After") != "60" || ids != nil {
				t.Fatalf("HTTP failure: IDs = %v, error = %v", ids, err)
			}
			if calls.Load() != 1 {
				t.Fatalf("HTTP calls = %d; want 1", calls.Load())
			}
		})
	}
}

func TestListModelsCancellationReachesHTTP(t *testing.T) {
	server, lifecycle := modeltest.NewBlockingServer(t, nil)
	model, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{APIKey: "test-key", BaseURL: server.URL, HTTPClient: server.Client()}, testMessagesDialect())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		ids, err := model.ListModels(ctx, 10, 4096)
		if ids != nil {
			done <- errors.New("canceled discovery returned IDs")
			return
		}
		done <- err
	}()
	<-lifecycle.Started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error = %v", err)
	}
	<-lifecycle.Stopped
}

func TestListModelsAcceptsEmptyCompleteList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(writer, strings.NewReader(`{"data":[],"has_more":false}`))
	}))
	defer server.Close()
	model, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{APIKey: "test-key", BaseURL: server.URL, HTTPClient: server.Client()}, testMessagesDialect())
	if err != nil {
		t.Fatal(err)
	}
	ids, err := model.ListModels(t.Context(), 1, 4096)
	if err != nil || len(ids) != 0 {
		t.Fatalf("empty list: IDs = %v, error = %v", ids, err)
	}
}

type modelListClosingBody struct {
	io.Reader
	closeErr error
	closed   int
}

func (m *modelListClosingBody) Close() error {
	m.closed++
	return m.closeErr
}

type modelListTransport struct{ body io.ReadCloser }

func (m modelListTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: m.body}, nil
}

func TestListModelsOwnsResponseCloseAndPreservesFailure(t *testing.T) {
	closeErr := errors.New("response close failed")
	body := &modelListClosingBody{Reader: strings.NewReader(`{"data":[],"has_more":false}`), closeErr: closeErr}
	client := &http.Client{Transport: modelListTransport{body: body}}
	model, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{APIKey: "test-key", HTTPClient: client}, testMessagesDialect())
	if err != nil {
		t.Fatal(err)
	}
	ids, err := model.ListModels(t.Context(), 10, 4096)
	if !errors.Is(err, closeErr) || ids != nil || body.closed != 1 {
		t.Fatalf("response ownership: IDs = %v, error = %v, close calls = %d", ids, err, body.closed)
	}
}
