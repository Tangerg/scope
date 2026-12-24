package bedrock_test

import (
	"bytes"
	jsonv2 "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/smithy-go/eventstream"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/models/bedrock"
)

func TestChat_BehaviorConformance(t *testing.T) {
	streamCase := func(t *testing.T) modeltest.StreamBehaviorCase {
		t.Helper()
		server, lifecycle := modeltest.NewBlockingServer(t, writeBedrockBehaviorEvent)
		return modeltest.StreamBehaviorCase{
			Streamer:  newBedrockBehaviorChat(t, server.URL),
			Lifecycle: lifecycle,
		}
	}
	modeltest.RunChatBehaviorContract(t, modeltest.ChatBehaviorContract{
		Request: newBedrockBehaviorRequest,
		CallCancellation: func(t *testing.T) modeltest.CallBehaviorCase {
			t.Helper()
			server, lifecycle := modeltest.NewBlockingServer(t, nil)
			return modeltest.CallBehaviorCase{
				Model:     newBedrockBehaviorChat(t, server.URL),
				Lifecycle: lifecycle,
			}
		},
		StreamCancellation: streamCase,
		EarlyStop:          streamCase,
		FirstError: func(t *testing.T) corechat.Streamer {
			t.Helper()
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				writer.Header().Set("Content-Type", bedrockEventStreamContentType)
				writer.WriteHeader(http.StatusOK)
				writeBedrockEvent(writer, "messageStart", []byte(`{"role":"assistant"}`))
				writeBedrockEvent(writer, "contentBlockDelta", mustBedrockJSON(map[string]any{
					"contentBlockIndex": 0,
					"delta":             map[string]any{"text": "before"},
				}))
				writeBedrockEvent(writer, "contentBlockDelta", []byte(`{"delta":`))
				writeBedrockEvent(writer, "contentBlockDelta", mustBedrockJSON(map[string]any{
					"contentBlockIndex": 0,
					"delta":             map[string]any{"text": "after"},
				}))
			}))
			t.Cleanup(server.Close)
			return newBedrockBehaviorChat(t, server.URL)
		},
	})
}

func newBedrockBehaviorRequest(t *testing.T) *corechat.Request {
	t.Helper()
	return &corechat.Request{
		Messages: []corechat.Message{corechat.NewUserMessage(corechat.NewTextPart("hello"))},
	}
}

func newBedrockBehaviorChat(t *testing.T, baseURL string) *bedrock.Chat {
	t.Helper()
	adapter, err := bedrock.NewChat(t.Context(), bedrock.ChatConfig{
		Region:         "us-east-1",
		BaseURL:        baseURL,
		Credentials:    &bedrock.Credentials{AccessKeyID: "id", SecretAccessKey: "secret"},
		DefaultOptions: corechat.Options{Model: "anthropic.claude-test"},
	})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	return adapter
}

const bedrockEventStreamContentType = "application/vnd.amazon.eventstream"

func writeBedrockBehaviorEvent(writer http.ResponseWriter) {
	writer.Header().Set("Content-Type", bedrockEventStreamContentType)
	writer.WriteHeader(http.StatusOK)
	writeBedrockEvent(writer, "messageStart", []byte(`{"role":"assistant"}`))
	writeBedrockEvent(writer, "contentBlockDelta", mustBedrockJSON(map[string]any{
		"contentBlockIndex": 0,
		"delta":             map[string]any{"text": "ready"},
	}))
	writer.(http.Flusher).Flush()
}

func writeBedrockEvent(writer http.ResponseWriter, eventType string, payload []byte) {
	writeBedrockMessage(writer, eventstream.EventMessageType, eventstream.EventTypeHeader, eventType, payload)
}

func writeBedrockException(writer http.ResponseWriter, exceptionType string, payload []byte) {
	writeBedrockMessage(writer, eventstream.ExceptionMessageType, eventstream.ExceptionTypeHeader, exceptionType, payload)
}

func writeBedrockMessage(writer http.ResponseWriter, messageType, typeHeader, name string, payload []byte) {
	message := eventstream.Message{
		Headers: eventstream.Headers{
			{Name: eventstream.MessageTypeHeader, Value: eventstream.StringValue(messageType)},
			{Name: typeHeader, Value: eventstream.StringValue(name)},
			{Name: eventstream.ContentTypeHeader, Value: eventstream.StringValue("application/json")},
		},
		Payload: payload,
	}
	var framed bytes.Buffer
	if err := eventstream.NewEncoder().Encode(&framed, message); err != nil {
		panic(err)
	}
	_, _ = writer.Write(framed.Bytes())
	if flusher, ok := writer.(http.Flusher); ok {
		flusher.Flush()
	}
}

func mustBedrockJSON(value any) []byte {
	encoded, err := jsonv2.Marshal(value)
	if err != nil {
		panic(err)
	}
	return encoded
}
