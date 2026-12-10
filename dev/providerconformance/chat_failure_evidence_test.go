package providerconformance_test

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/models/anthropic"
	"github.com/Tangerg/scope/models/bedrock"
	"github.com/Tangerg/scope/models/google"
	"github.com/Tangerg/scope/models/mistral"
	"github.com/Tangerg/scope/models/ollama"
	"github.com/Tangerg/scope/models/openai"
)

func TestChatLocalRejectionPreservesNonExecutionEvidence(t *testing.T) {
	for name, create := range map[string]func(*testing.T, string) (chat.Model, error){
		"openai-chat": func(t *testing.T, url string) (chat.Model, error) {
			return openai.NewChatCompletions(t.Context(), openai.ChatModelConfig{APIKey: "test", BaseURL: url, DefaultOptions: chat.Options{Model: "test"}})
		},
		"openai-responses": func(t *testing.T, url string) (chat.Model, error) {
			return openai.NewResponses(t.Context(), openai.ChatModelConfig{APIKey: "test", BaseURL: url, DefaultOptions: chat.Options{Model: "test"}})
		},
		"anthropic": func(t *testing.T, url string) (chat.Model, error) {
			return anthropic.NewMessages(t.Context(), anthropic.MessagesConfig{APIKey: "test", BaseURL: url, DefaultOptions: chat.Options{Model: "test", MaxOutputTokens: new(int64(32))}})
		},
		"google": func(t *testing.T, url string) (chat.Model, error) {
			return google.NewChat(t.Context(), google.ChatConfig{APIKey: "test", BaseURL: url, DefaultOptions: chat.Options{Model: "test"}})
		},
		"mistral": func(t *testing.T, url string) (chat.Model, error) {
			return mistral.NewChat(t.Context(), mistral.ChatConfig{APIKey: "test", BaseURL: url, DefaultOptions: chat.Options{Model: "test"}})
		},
		"ollama": func(t *testing.T, url string) (chat.Model, error) {
			return ollama.NewChat(t.Context(), ollama.ChatConfig{BaseURL: url, DefaultOptions: chat.Options{Model: "test"}})
		},
		"bedrock": func(t *testing.T, url string) (chat.Model, error) {
			return bedrock.NewChat(t.Context(), bedrock.ChatConfig{BaseURL: url, Region: "us-east-1", Credentials: &bedrock.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, DefaultOptions: chat.Options{Model: "test"}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			server := modeltest.JSONServer(http.StatusBadRequest, `{}`, func(*http.Request) { calls.Add(1) })
			defer server.Close()
			model, err := create(t, server.URL)
			if err != nil {
				t.Fatal(err)
			}
			_, err = model.Call(t.Context(), nil)
			if invocation.ClassifyFailure(err) != invocation.FailureNotExecuted || calls.Load() != 0 {
				t.Fatalf("error=%v provider calls=%d", err, calls.Load())
			}
			if name == "openai-responses" || name == "anthropic" {
				support, ok := model.(chat.ToolDiscoverySupport)
				if !ok || !support.SupportsToolDiscovery(chat.ToolDiscoveryHosted) {
					t.Fatal("binding lost native tool discovery")
				}
				return
			}
			request := &chat.Request{
				Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("find a report"))},
				Discovery: &chat.ToolDiscovery{Mode: chat.ToolDiscoveryHosted, Deferred: []tool.Definition{
					{Name: "lookup", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))},
				}},
			}
			response, err := model.Call(t.Context(), request)
			if response != nil || !errors.Is(err, errors.ErrUnsupported) || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted || calls.Load() != 0 {
				t.Fatalf("unsupported discovery: response=%v error=%v provider calls=%d", response, err, calls.Load())
			}
		})
	}
}
