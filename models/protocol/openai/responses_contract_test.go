package openai_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func TestResponsesToolsPreserveNonStrictSchema(t *testing.T) {
	for _, schema := range []string{
		`{"type":"object","properties":{"city":{"type":"string"}}}`,
		`{"type":"object","properties":{"address":{"type":"object","properties":{"city":{"type":"string"}}}},"required":["address"]}`,
		`{"type":"object","properties":{}}`,
	} {
		t.Run(schema, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls++
				var body struct {
					Tools []struct {
						Strict     *bool          `json:"strict"`
						Parameters map[string]any `json:"parameters"`
					} `json:"tools"`
				}
				if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
					t.Error(err)
				}
				if len(body.Tools) != 1 {
					t.Errorf("tools = %#v", body.Tools)
					return
				}
				sent := body.Tools[0]
				if sent.Strict == nil || *sent.Strict {
					t.Errorf("strict = %v, want explicit false", sent.Strict)
				}
				var expected map[string]any
				if err := jsonv2.Unmarshal([]byte(schema), &expected); err != nil {
					t.Error(err)
				}
				if !reflect.DeepEqual(sent.Parameters, expected) {
					t.Errorf("schema = %#v, want %#v", sent.Parameters, expected)
				}
				if strings.HasSuffix(request.URL.Path, "/input_tokens") {
					writer.Header().Set("Content-Type", "application/json")
					_, _ = writer.Write([]byte(`{"input_tokens":10}`))
					return
				}
				writeResponsesCompletion(writer)
			}))
			defer server.Close()
			model := newResponsesModel(t, server.URL, "test-model")
			request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("weather"))}, Tools: []tool.Definition{{Name: "weather", InputSchema: jsonschema.MustParse(json.RawMessage(schema))}}}
			if _, err := model.Call(t.Context(), request); err != nil {
				t.Fatal(err)
			}
			if count, err := model.CountInputTokens(t.Context(), request); err != nil || count != 10 {
				t.Fatalf("count = %d, %v", count, err)
			}
			if calls != 2 {
				t.Fatalf("calls = %d", calls)
			}
		})
	}
}

func TestResponsesCountUsesTheGenerationInput(t *testing.T) {
	var generated, counted map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := jsonv2.UnmarshalRead(r.Body, &body); err != nil {
			t.Error(err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/responses/input_tokens" {
			counted = body
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"input_tokens":42}`))
			return
		}
		generated = body
		writeResponsesCompletion(w)
	}))
	defer server.Close()
	dialect := testResponsesDialect()
	dialect.PrepareRequest = func(_ *chat.Request, target *openaiprotocol.CompatibleResponsesRequest) error {
		if err := target.SetExtraField("truncation", "auto"); err != nil {
			return err
		}
		return target.SetExtraField("max_steps", 3)
	}
	model, err := openaiprotocol.NewResponses(t.Context(), openaiprotocol.ChatModelConfig{
		APIKey: "test", BaseURL: server.URL, DefaultOptions: chat.Options{Model: "gpt-5"},
	}, dialect)
	if err != nil {
		t.Fatal(err)
	}
	request := &chat.Request{
		Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("forecast"))},
		Tools: []tool.Definition{{
			Name: "weather", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`)),
		}},
		ToolChoice: &chat.ToolChoice{Mode: chat.ToolChoiceNamed, Name: "weather", Parallelism: chat.ToolParallelismSingle},
	}
	if err := request.Options.Extensions.Set(openaiprotocol.ResponsesRequestExtensionKey, map[string]any{
		"conversation": map[string]any{"id": "conv_42"},
		"text":         map[string]any{"verbosity": "low"}, "service_tier": "flex",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Call(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if count, err := model.CountInputTokens(t.Context(), request); err != nil || count != 42 {
		t.Fatalf("count = %d, %v", count, err)
	}
	for _, name := range []string{"model", "input", "tool_choice", "tools", "parallel_tool_calls", "conversation", "truncation", "text"} {
		if value, found := generated[name]; !found || !reflect.DeepEqual(counted[name], value) {
			t.Errorf("%s differs: generated %v, counted %v", name, value, counted[name])
		}
	}
	for _, name := range []string{"service_tier", "max_steps"} {
		if _, found := counted[name]; found || generated[name] == nil {
			t.Errorf("generation-only %s: generated %v, counted %v", name, generated[name], counted[name])
		}
	}
}

func TestResponsesRejectsUnsupportedAssistantMedia(t *testing.T) {
	value, err := media.NewURI("image/png", "https://example.com/image.png")
	if err != nil {
		t.Fatal(err)
	}
	model := newResponsesModel(t, "http://127.0.0.1:1", "test-model")
	request := &chat.Request{Messages: []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("draw")),
		chat.NewAssistantMessage(chat.NewMediaPart(value)),
		chat.NewUserMessage(chat.NewTextPart("edit it")),
	}}
	if validateErr := request.Validate(); validateErr != nil {
		t.Fatal(validateErr)
	}
	const unsupported = "messages[1]: parts[0]"
	if _, err = model.Call(t.Context(), request); err == nil || !strings.Contains(err.Error(), unsupported) {
		t.Fatalf("Call() = %v, want an error at %s", err, unsupported)
	}
	if _, err = model.CountInputTokens(t.Context(), request); err == nil || !strings.Contains(err.Error(), unsupported) {
		t.Fatalf("CountInputTokens() = %v, want an error at %s", err, unsupported)
	}
}

func TestResponsesRejectsCoreOwnedExtensions(t *testing.T) {
	for _, test := range []struct {
		name   string
		fields map[string]any
	}{
		{"model", map[string]any{"model": "native-model"}},
		{"input", map[string]any{"input": "native-input"}},
		{"instructions", map[string]any{"instructions": "native-guidance"}},
		{"tools", map[string]any{"tools": []any{}}},
		{"max_output_tokens", map[string]any{"max_output_tokens": 222}},
		{"temperature", map[string]any{"temperature": 0.25}},
		{"top_p", map[string]any{"top_p": 0.9}},
		{"stream", map[string]any{"stream": false}},
		{"tool_choice", map[string]any{"tool_choice": "auto"}},
		{"parallel_tool_calls", map[string]any{"parallel_tool_calls": false}},
		{"reasoning.effort", map[string]any{"reasoning": map[string]any{"effort": "high"}}},
		{"text.format", map[string]any{"text": map[string]any{"format": map[string]any{"type": "json_object"}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, defaults := range []bool{false, true} {
				options := chat.Options{}
				if err := options.Extensions.Set(openaiprotocol.ResponsesRequestExtensionKey, test.fields); err != nil {
					t.Fatal(err)
				}
				config := openaiprotocol.ChatModelConfig{APIKey: "test", BaseURL: "http://127.0.0.1:1", DefaultOptions: chat.Options{Model: "test-model"}}
				request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))}}
				if defaults {
					config.DefaultOptions.Extensions = options.Extensions
				} else {
					request.Options = options
				}
				model, err := openaiprotocol.NewResponses(t.Context(), config, testResponsesDialect())
				if defaults {
					if err == nil || !errors.Is(err, metadata.ErrCoreOwnedField) {
						t.Fatalf("NewResponses = %v", err)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				_, err = model.Call(t.Context(), request)
				if err == nil || !errors.Is(err, metadata.ErrCoreOwnedField) {
					t.Fatalf("Call = %v", err)
				}
				_, err = model.CountInputTokens(t.Context(), request)
				if err == nil || !errors.Is(err, metadata.ErrCoreOwnedField) {
					t.Fatalf("CountInputTokens = %v", err)
				}
			}
		})
	}
}
