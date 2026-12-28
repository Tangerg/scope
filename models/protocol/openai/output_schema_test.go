package openai_test

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"net/http"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/jsonschema"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func TestOutputSchemaReachesTheProviderAsWritten(t *testing.T) {
	boundary := new(numericTransport)
	config := openaiprotocol.ChatModelConfig{
		APIKey: "test", BaseURL: "https://provider.example.test", HTTPClient: &http.Client{Transport: boundary},
		DefaultOptions: chat.Options{Model: "test"},
	}
	chatModel, err := openaiprotocol.NewChatCompletions(t.Context(), config, testChatDialect())
	if err != nil {
		t.Fatal(err)
	}
	responsesModel, err := openaiprotocol.NewResponses(t.Context(), config, testResponsesDialect())
	if err != nil {
		t.Fatal(err)
	}
	format, err := chat.NewJSONSchemaOutputFormat(chat.JSONSchemaConfig{
		Name: "result", Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"name": {"type": "string", "minLength": 2, "format": "uri"},
				"amount": {"oneOf": [{"type": "integer", "maximum": 18446744073709551615}, {"type": "null"}]},
				"extra": true
			},
			"allOf": [{"minProperties": 1}]
		}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	request := &chat.Request{
		Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("answer"))},
		Options:  chat.Options{OutputFormat: &format},
	}
	type definition struct {
		Schema json.RawMessage `json:"schema"`
		Strict bool            `json:"strict"`
	}
	var chatBody struct {
		ResponseFormat struct {
			JSONSchema definition `json:"json_schema"`
		} `json:"response_format"`
	}
	var generationBody, countBody struct {
		Text struct {
			Format definition `json:"format"`
		} `json:"text"`
	}
	for _, endpoint := range []struct {
		name   string
		send   func() error
		body   any
		format *definition
	}{
		{"chat completions", func() error { _, err := chatModel.Call(t.Context(), request); return err }, &chatBody, &chatBody.ResponseFormat.JSONSchema},
		{"responses", func() error { _, err := responsesModel.Call(t.Context(), request); return err }, &generationBody, &generationBody.Text.Format},
		{"input tokens", func() error { _, err := responsesModel.CountInputTokens(t.Context(), request); return err }, &countBody, &countBody.Text.Format},
	} {
		t.Run(endpoint.name, func(t *testing.T) {
			boundary.calls = 0
			sendErr := endpoint.send()
			if boundary.calls != 1 {
				t.Fatalf("requests = %d, error = %v", boundary.calls, sendErr)
			}
			if err := jsonv2.Unmarshal(boundary.body, endpoint.body); err != nil {
				t.Fatal(err)
			}
			sent, err := jsonschema.Parse(endpoint.format.Schema)
			if err != nil {
				t.Fatal(err)
			}
			if !endpoint.format.Strict || !bytes.Equal(sent.JSON(), format.Schema.JSON()) {
				t.Fatalf("strict = %t, schema = %s, want %s", endpoint.format.Strict, sent.JSON(), format.Schema.JSON())
			}
		})
	}
}
