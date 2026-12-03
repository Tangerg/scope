package anthropic_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/protocol/anthropic"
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
		"NewMessages": func(endpoint string, client *http.Client) (bool, error) {
			model, err := anthropic.NewMessages(t.Context(), anthropic.MessagesConfig{APIKey: "test-key", BaseURL: endpoint, HTTPClient: client}, testMessagesDialect())
			return model == nil, err
		},

		"compatible NewMessages": func(endpoint string, client *http.Client) (bool, error) {
			model, err := anthropic.NewMessages(t.Context(), anthropic.MessagesConfig{APIKey: "test-key", BaseURL: endpoint, HTTPClient: client}, anthropic.Dialect{Provider: "compatible", Revision: anthropic.MessagesRevision20261021, APIKeyScheme: anthropic.APIKeySchemeBearer})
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

func TestBindingCallsExplicitEndpointWithInvalidEnvironmentURL(t *testing.T) {
	t.Setenv("ANTHROPIC_BASE_URL", "%")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "environment-token")
	t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "X-Environment: must-not-be-sent")
	headers := http.Header{"X-Binding": []string{"frozen"}}
	var calls atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.Method != http.MethodPost || request.URL.Path != "/explicit/v1/messages" {
			t.Errorf("request = %s %s", request.Method, request.URL)
		}
		for name, want := range map[string]string{
			"Authorization": "Bearer test-key", "Anthropic-Version": "2026-10-21", "X-Binding": "frozen",
			"X-Api-Key": "", "X-Environment": "",
		} {
			if got := request.Header.Get(name); got != want {
				t.Errorf("%s = %q; want %q", name, got, want)
			}
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		writeAnthropicBehaviorStart(writer)
		writeAnthropicBehaviorEvent(writer, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ready"}}`)
		writeAnthropicBehaviorEvent(writer, "content_block_stop", `{"type":"content_block_stop","index":0}`)
		writeAnthropicBehaviorEvent(writer, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":1}}`)
		writeAnthropicBehaviorEvent(writer, "message_stop", `{"type":"message_stop"}`)
	}))
	defer server.Close()
	model, err := anthropic.NewMessages(t.Context(), anthropic.MessagesConfig{
		APIKey: "test-key", BaseURL: server.URL + "/explicit", HTTPClient: server.Client(), Headers: headers,
		DefaultOptions: corechat.Options{Model: "claude-test"},
	}, testMessagesDialect(),
	)
	if err != nil {
		t.Fatal(err)
	}
	headers.Set("X-Binding", "mutated")
	t.Setenv("ANTHROPIC_BASE_URL", "/another-invalid-value")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "changed-environment-token")
	response, err := model.Call(t.Context(), &corechat.Request{
		Messages: []corechat.Message{corechat.NewUserMessage(corechat.NewTextPart("hello"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.Output == nil || response.Output.Message == nil || len(response.Output.Message.Parts) != 1 || response.Output.Message.Parts[0].Text != "ready" {
		t.Fatalf("response = %#v", response)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("HTTP calls = %d; want 1", got)
	}
}

func TestBindingPreservesHTTPClientRedirectPolicy(t *testing.T) {
	var calls, redirects atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if request.URL.Path == "/v1/models" {
			http.Redirect(writer, request, "/redirected", http.StatusTemporaryRedirect)
			return
		}
		t.Error("HTTP client redirect policy was bypassed")
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"data":[],"has_more":false}`)
	}))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		redirects.Add(1)
		return http.ErrUseLastResponse
	}
	model, err := anthropic.NewMessages(t.Context(), anthropic.MessagesConfig{
		APIKey: "test-key", BaseURL: server.URL, HTTPClient: client,
	}, testMessagesDialect(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, listErr := model.ListModels(t.Context(), 1, 1024); listErr == nil {
		t.Fatal("rejected redirect became a successful model listing")
	}
	if calls.Load() != 1 || redirects.Load() != 1 {
		t.Fatalf("HTTP calls = %d, redirects = %d; want 1 each", calls.Load(), redirects.Load())
	}
}

// The SDK's own client reads ANTHROPIC_BASE_URL; the binding's Config is its
// only configuration source.
func TestEmptyBaseURLSelectsTheDefaultEndpointWhateverTheEnvironment(t *testing.T) {
	t.Setenv("ANTHROPIC_BASE_URL", "https://environment.example.test/")
	transport := &bindingTransport{}
	model, err := anthropic.NewMessages(t.Context(), anthropic.MessagesConfig{APIKey: "test-key", HTTPClient: &http.Client{Transport: transport}}, testMessagesDialect())
	if err != nil {
		t.Fatal(err)
	}
	if transport.calls != 0 {
		t.Fatal("default binding performed construction HTTP I/O")
	}
	if _, listErr := model.ListModels(t.Context(), 1, 1024); listErr == nil {
		t.Fatal("injected transport failure was lost")
	}
	if transport.requestURL != "https://api.anthropic.com/v1/models?limit=1" || transport.calls != 1 {
		t.Fatalf("default endpoint = %q, calls = %d", transport.requestURL, transport.calls)
	}
}
