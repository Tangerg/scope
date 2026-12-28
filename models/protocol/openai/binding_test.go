package openai_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/moderation"
	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/core/transcription"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

type bindingTransport struct {
	calls      int
	requestURL string
}

func (b *bindingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	b.calls++
	b.requestURL = request.URL.String()
	return nil, errors.New("unexpected construction HTTP I/O")
}

func TestConstructorsValidateHTTPBindingWithoutIO(t *testing.T) {
	constructors := map[string]func(string, *http.Client) (bool, error){
		"NewChatCompletions": func(endpoint string, client *http.Client) (bool, error) {
			model, err := openaiprotocol.NewChatCompletions(t.Context(), openaiprotocol.ChatModelConfig{APIKey: "test-key", BaseURL: endpoint, HTTPClient: client}, testChatDialect())
			return model == nil, err
		},
		"NewResponses": func(endpoint string, client *http.Client) (bool, error) {
			model, err := openaiprotocol.NewResponses(t.Context(), openaiprotocol.ChatModelConfig{APIKey: "test-key", BaseURL: endpoint, HTTPClient: client}, testResponsesDialect())
			return model == nil, err
		},
		"NewEmbeddingModel": func(endpoint string, client *http.Client) (bool, error) {
			model, err := openaiprotocol.NewEmbeddingModel(t.Context(), openaiprotocol.EmbeddingModelConfig{DefaultOptions: embedding.Options{Model: "test-model"}, APIKey: "test-key", BaseURL: endpoint, HTTPClient: client, Provider: "openai"})
			return model == nil, err
		},
		"NewImageModel": func(endpoint string, client *http.Client) (bool, error) {
			model, err := openaiprotocol.NewImageModel(t.Context(), openaiprotocol.ImageModelConfig{DefaultOptions: image.Options{Model: "test-model"}, APIKey: "test-key", BaseURL: endpoint, HTTPClient: client, Provider: "openai"})
			return model == nil, err
		},
		"NewModerationModel": func(endpoint string, client *http.Client) (bool, error) {
			model, err := openaiprotocol.NewModerationModel(t.Context(), openaiprotocol.ModerationModelConfig{DefaultOptions: moderation.Options{Model: "test-model"}, APIKey: "test-key", BaseURL: endpoint, HTTPClient: client, Provider: "openai"})
			return model == nil, err
		},
		"NewSpeechModel": func(endpoint string, client *http.Client) (bool, error) {
			model, err := openaiprotocol.NewSpeechModel(t.Context(), openaiprotocol.SpeechModelConfig{DefaultOptions: speech.Options{Model: "test-model"}, APIKey: "test-key", BaseURL: endpoint, HTTPClient: client, Provider: "openai"})
			return model == nil, err
		},
		"NewTranscriptionModel": func(endpoint string, client *http.Client) (bool, error) {
			model, err := openaiprotocol.NewTranscriptionModel(t.Context(), openaiprotocol.TranscriptionModelConfig{DefaultOptions: transcription.Options{Model: "test-model"}, APIKey: "test-key", BaseURL: endpoint, HTTPClient: client, Provider: "openai"})
			return model == nil, err
		},
		"NewAudioTranslationModel": func(endpoint string, client *http.Client) (bool, error) {
			model, err := openaiprotocol.NewAudioTranslationModel(t.Context(), openaiprotocol.AudioTranslationModelConfig{DefaultOptions: transcription.Options{Model: "test-model"}, APIKey: "test-key", BaseURL: endpoint, HTTPClient: client, Provider: "openai"})
			return model == nil, err
		},
		"compatible NewChatCompletions": func(endpoint string, client *http.Client) (bool, error) {
			model, err := openaiprotocol.NewChatCompletions(t.Context(), openaiprotocol.ChatModelConfig{APIKey: "test-key", BaseURL: endpoint, HTTPClient: client}, openaiprotocol.DialectConfig{Provider: "deepseek", TokenLimitField: openaiprotocol.TokenLimitMaxTokens})
			return model == nil, err
		},
	}
	for name, construct := range constructors {
		t.Run(name, func(t *testing.T) {
			transport := &bindingTransport{}
			client := &http.Client{Transport: transport}
			for _, endpoint := range []string{"%", "/relative", "//example.test/path", "ftp://example.test", "https://", "https://:443", "https://example.test:bad", "https://example.test/\x00", "https://user:pass@example.test/path", "https://example.test/path?key=value", "https://example.test/path?", "https://example.test/path#section", "https://example.test/path#"} {
				missing, err := construct(endpoint, client)
				if err == nil || !missing {
					t.Errorf("BaseURL %q: nil model = %t, error = %v", endpoint, missing, err)
				}
			}
			for _, endpoint := range []string{"", "http://localhost:1234/proxy/prefix"} {
				missing, err := construct(endpoint, client)
				if endpoint == "" && strings.HasPrefix(name, "compatible ") {
					if !missing || err == nil {
						t.Fatalf("compatible binding accepted an implicit official endpoint")
					}
					continue
				}
				if err != nil || missing {
					t.Errorf("BaseURL %q: nil model = %t, error = %v", endpoint, missing, err)
				}
			}
			if transport.calls != 0 {
				t.Fatalf("construction made %d HTTP calls", transport.calls)
			}
		})
	}
}

// openai.NewClient reads OPENAI_BASE_URL.
func TestEmptyBaseURLSelectsTheDefaultEndpointWhateverTheEnvironment(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "https://environment.example.test/v1/")
	transport := &bindingTransport{}
	model, err := openaiprotocol.NewChatCompletions(t.Context(), openaiprotocol.ChatModelConfig{APIKey: "test-key", HTTPClient: &http.Client{Transport: transport}}, testChatDialect())
	if err != nil {
		t.Fatal(err)
	}
	if transport.calls != 0 {
		t.Fatal("default binding performed construction HTTP I/O")
	}
	if _, listErr := model.ListModels(t.Context(), 1, 1024); listErr == nil {
		t.Fatal("injected transport failure was lost")
	}
	if transport.requestURL != "https://api.openai.com/v1/models" || transport.calls != 1 {
		t.Fatalf("default endpoint = %q, calls = %d", transport.requestURL, transport.calls)
	}
}

func TestExplicitBindingExecutesWithInvalidUnusedEnvironment(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "%zz")
	t.Setenv("OPENAI_API_KEY", "another-provider-key")
	t.Setenv("OPENAI_ORG_ID", "another-provider-org")
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer explicit-key" || request.Header.Get("OpenAI-Organization") != "" {
			t.Errorf("ambient authentication leaked: headers=%v", request.Header)
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		switch request.URL.Path {
		case "/chat/completions":
			io.WriteString(writer, "data: {\"id\":\"response-1\",\"model\":\"model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		case "/responses":
			io.WriteString(writer, `data: {"type":"response.output_text.delta","item_id":"message-1","output_index":0,"content_index":0,"delta":"answer"}

data: {"type":"response.completed","response":{"id":"response-1","status":"completed","output":[{"type":"message","id":"message-1","role":"assistant","content":[{"type":"output_text","text":"answer"}]}]}}

`)
		default:
			t.Errorf("unexpected path=%s", request.URL.Path)
		}
	}))
	defer server.Close()
	completions, err := openaiprotocol.NewChatCompletions(t.Context(), openaiprotocol.ChatModelConfig{APIKey: "explicit-key", BaseURL: server.URL, DefaultOptions: chat.Options{Model: "model"}}, testChatDialect())
	if err != nil {
		t.Fatal(err)
	}
	responses, err := openaiprotocol.NewResponses(t.Context(), openaiprotocol.ChatModelConfig{APIKey: "explicit-key", BaseURL: server.URL, DefaultOptions: chat.Options{Model: "model"}}, testResponsesDialect())
	if err != nil {
		t.Fatal(err)
	}
	for name, model := range map[string]chat.Model{"completions": completions, "responses": responses} {
		t.Run(name, func(t *testing.T) {
			request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("question"))}}
			response, err := model.Call(t.Context(), request)
			if err != nil || response.Message.Text() != "answer" {
				t.Fatalf("response=%v error=%v", response, err)
			}
		})
	}
}
