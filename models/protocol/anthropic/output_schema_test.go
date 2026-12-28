package anthropic_test

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"net/http"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/jsonschema"
	anthropicprotocol "github.com/Tangerg/scope/models/protocol/anthropic"
)

func TestOutputSchemaReachesTheProviderAsWritten(t *testing.T) {
	boundary := new(numericTransport)
	model, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{
		APIKey: "test", BaseURL: "https://provider.example.test", HTTPClient: &http.Client{Transport: boundary},
		DefaultOptions: chat.Options{Model: "test"},
	}, testMessagesDialect())
	if err != nil {
		t.Fatal(err)
	}
	format, err := chat.NewJSONSchemaOutputFormat(chat.JSONSchemaConfig{
		Name: "result", Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"name": {"type": "string", "minLength": 2, "pattern": "\\bword\\b"},
				"amount": {"type": "integer", "minimum": 0, "maximum": 18446744073709551615},
				"next": {"$ref": "#"}
			}
		}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	request := &chat.Request{
		Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("answer"))},
		Options:  chat.Options{OutputFormat: &format},
	}
	for _, endpoint := range []struct {
		name string
		send func() error
	}{
		{"generation", func() error { _, err := model.Call(t.Context(), request); return err }},
		{"input tokens", func() error { _, err := model.CountInputTokens(t.Context(), request); return err }},
	} {
		t.Run(endpoint.name, func(t *testing.T) {
			boundary.calls = 0
			sendErr := endpoint.send()
			if boundary.calls != 1 {
				t.Fatalf("requests = %d, error = %v", boundary.calls, sendErr)
			}
			var body struct {
				OutputConfig struct {
					Format struct {
						Schema json.RawMessage `json:"schema"`
					} `json:"format"`
				} `json:"output_config"`
			}
			if err := jsonv2.Unmarshal(boundary.body, &body); err != nil {
				t.Fatal(err)
			}
			sent, err := jsonschema.Parse(body.OutputConfig.Format.Schema)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(sent.JSON(), format.Schema.JSON()) {
				t.Fatalf("schema = %s, want %s", sent.JSON(), format.Schema.JSON())
			}
		})
	}
}
