package anthropic_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	sdkanthropic "github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/httpguard"
	anthropicprotocol "github.com/Tangerg/scope/models/protocol/anthropic"
)

func TestMessagesRetainTruncatedErrorResponse(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			var calls atomic.Int32
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Length", "100")
				w.Header().Set("Request-Id", "truncated-42")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":`))
			}))
			defer endpoint.Close()
			model, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{
				APIKey: "test", BaseURL: endpoint.URL, DefaultOptions: chat.Options{Model: "model"}, MaxRetries: new(1),
			}, testMessagesDialect())
			if err != nil {
				t.Fatal(err)
			}
			request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))}}
			if stream {
				_, err = model.Call(t.Context(), request)
			} else {
				_, err = model.CountInputTokens(t.Context(), request)
			}
			response, ok := errors.AsType[*httpguard.ResponseError](err)
			if !errors.Is(err, io.ErrUnexpectedEOF) || !ok || response.HTTPStatus() != http.StatusBadRequest ||
				response.RequestID() != "truncated-42" || calls.Load() != 1 {
				t.Fatalf("err=%v calls=%d", err, calls.Load())
			}
		})
	}
}

func TestMessagesHonorsTransportRetryCount(t *testing.T) {
	for _, retries := range []int{0, 1} {
		t.Run(fmt.Sprint(retries), func(t *testing.T) {
			var calls atomic.Int32
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("retry-after-ms", "1")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`))
			}))
			defer endpoint.Close()
			model, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{APIKey: "test", BaseURL: endpoint.URL, DefaultOptions: chat.Options{Model: "model"}, MaxRetries: &retries}, testMessagesDialect())
			if err != nil {
				t.Fatal(err)
			}
			_, err = model.Call(t.Context(), &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("test"))}})
			native, ok := errors.AsType[*sdkanthropic.Error](err)
			if !ok || native.StatusCode != http.StatusServiceUnavailable || native.Message != "busy" || int(calls.Load()) != 1+retries {
				t.Fatalf("call returned %v after %d requests, want failure after %d", err, calls.Load(), 1+retries)
			}
		})
	}
}
