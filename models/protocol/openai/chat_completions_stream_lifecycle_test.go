package openai_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
	"github.com/Tangerg/scope/models/protocol/openai/openaitest"
)

func TestStreamRejectsGenerationAfterFinish(t *testing.T) {
	for name, tail := range map[string]string{
		"text":          `{"index":0,"delta":{"content":"late"}}`,
		"reasoning":     `{"index":0,"delta":{"reasoning_content":"late"}}`,
		"refusal":       `{"index":0,"delta":{"refusal":"late"}}`,
		"tool":          `{"index":0,"delta":{"tool_calls":[{"index":0,"id":"late","type":"function","function":{"name":"lookup","arguments":"{}"}}]}}`,
		"audio":         `{"index":0,"delta":{"audio":{"id":"late","data":"YXVkaW8="}}}`,
		"second finish": `{"index":0,"delta":{},"finish_reason":"length"}`,
	} {
		t.Run(name, func(t *testing.T) {
			adapter := newLifecycleStreamModel(t, []string{
				`{"index":0,"delta":{"content":"answer"},"finish_reason":"stop"}`, tail,
			})
			request := newToolStreamRequest(t)
			response, err := adapter.Call(t.Context(), request)
			if response != nil || !errors.Is(err, chat.ErrInvalidResponse) {
				t.Fatalf("Call returned %#v, %v; want ErrInvalidResponse", response, err)
			}
			var streamErr error
			for delta, err := range adapter.Stream(t.Context(), request) {
				if err != nil {
					streamErr = err
					break
				}
				if delta.FinishReason != "" {
					t.Fatalf("invalid stream completed: %#v", delta)
				}
			}
			if !errors.Is(streamErr, chat.ErrInvalidResponse) {
				t.Fatalf("Stream error = %v", streamErr)
			}
		})
	}
}

func TestStreamAcceptsAudioExpiryAndUsageAfterFinish(t *testing.T) {
	adapter := newLifecycleStreamModel(t, []string{
		`{"index":0,"delta":{"content":"answer","audio":{"id":"audio-1","data":"YXVkaW8="}},"finish_reason":"stop"}`,
		`{"index":0,"delta":{"audio":{"expires_at":1770000002}}}`,
	})
	response, err := adapter.Call(t.Context(), newToolStreamRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	parts := response.Message.Parts
	if len(parts) != 2 || parts[0].Text != "answer" || parts[1].Media == nil || parts[1].Media.ID != "audio-1" || response.Metadata.Usage.OutputTokens != 2 || response.FinishReason != chat.FinishReasonStop {
		t.Fatalf("audio tail lost output or usage: %#v", response)
	}
}

func TestStreamPreservesNativeFinishReason(t *testing.T) {
	for native, want := range map[string]chat.FinishReason{
		"insufficient_system_resource": chat.FinishReasonOther,
		"stop":                         chat.FinishReasonStop,
	} {
		adapter := newLifecycleStreamModel(t, []string{
			`{"index":0,"delta":{"content":"answer"},"finish_reason":"` + native + `"}`,
		})
		response, err := adapter.Call(t.Context(), newToolStreamRequest(t))
		if err != nil {
			t.Fatal(err)
		}
		if response.FinishReason != want || response.Metadata.NativeFinishReason != native {
			t.Fatalf("finish = %q, native = %q, want %q behind %q", response.FinishReason, response.Metadata.NativeFinishReason, native, want)
		}
	}
}

func TestStreamRejectsMalformedAudio(t *testing.T) {
	for name, audio := range map[string]string{
		"array":      `[]`,
		"string":     `"audio"`,
		"identifier": `{"id":42}`,
		"data":       `{"data":42}`,
		"encoding":   `{"data":"%"}`,
		"transcript": `{"transcript":42}`,
		"identity":   `{"id":"audio-2"}`,
	} {
		t.Run(name, func(t *testing.T) {
			adapter := newLifecycleStreamModel(t, []string{
				`{"index":0,"delta":{"audio":{"id":"audio-1"}}}`,
				`{"index":0,"delta":{"content":"answer","audio":` + audio + `},"finish_reason":"stop"}`,
			})
			request := newToolStreamRequest(t)
			if response, err := adapter.Call(t.Context(), request); response != nil || !errors.Is(err, chat.ErrInvalidResponse) {
				t.Fatalf("Call returned %#v, %v; want ErrInvalidResponse", response, err)
			}
			var streamErr error
			for _, err := range adapter.Stream(t.Context(), request) {
				if err != nil {
					streamErr = err
					break
				}
			}
			if !errors.Is(streamErr, chat.ErrInvalidResponse) {
				t.Fatalf("Stream error = %v", streamErr)
			}
		})
	}
}

func TestStreamNullErrorStatesNoFailure(t *testing.T) {
	adapter := newChunkStreamModel(t, []string{`{"id":"lifecycle","model":"model","choices":[{"index":0,"delta":{"content":"answer"}}],"error":null}`})
	if response, err := adapter.Call(t.Context(), newToolStreamRequest(t)); response != nil || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
		t.Fatalf("Call returned %#v, %v; want an unknown outcome", response, err)
	}
}

func newLifecycleStreamModel(t *testing.T, choices []string) *openaiprotocol.ChatCompletions {
	t.Helper()
	chunks := make([]string, 0, len(choices)+1)
	for _, choice := range choices {
		chunks = append(chunks, fmt.Sprintf(`{"id":"lifecycle","model":"model","choices":[%s]}`, choice))
	}
	return newChunkStreamModel(t, append(chunks, `{"id":"lifecycle","model":"model","choices":[],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`))
}

func newChunkStreamModel(t *testing.T, chunks []string) *openaiprotocol.ChatCompletions {
	t.Helper()
	server := openaitest.ChatCompletionsServer(chunks)
	t.Cleanup(server.Close)
	adapter, err := openaiprotocol.NewChatCompletions(t.Context(), openaiprotocol.ChatModelConfig{
		APIKey: "test-key", BaseURL: server.URL, DefaultOptions: chat.Options{Model: "model"},
	}, newTextReasoningDialect(t, openaiprotocol.TextReasoningConfig{Fields: []openaiprotocol.TextReasoningField{openaiprotocol.TextReasoningContent}, Replay: openaiprotocol.TextReasoningReplayNever}))
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}
