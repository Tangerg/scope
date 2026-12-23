package bedrock_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	corechat "github.com/Tangerg/scope/core/chat"
)

func TestChatSendsTheOutputOptions(t *testing.T) {
	format, err := corechat.NewJSONSchemaOutputFormat(corechat.JSONSchemaConfig{
		Name: "answer", Description: "The answer.", Schema: json.RawMessage(`{"type":"object"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	const textFormat = `"textFormat":{"type":"json_schema","structure":{"jsonSchema":{"name":"answer","description":"The answer.","schema":"{\"type\":\"object\"}"}}}`
	for _, test := range []struct {
		name    string
		options corechat.Options
		want    string
	}{
		{name: "neither", want: `null`},
		{name: "effort", options: corechat.Options{ReasoningEffort: "max"}, want: `{"effort":"max"}`},
		{name: "schema", options: corechat.Options{OutputFormat: &format}, want: `{` + textFormat + `}`},
		{name: "both", options: corechat.Options{ReasoningEffort: "low", OutputFormat: &format}, want: `{"effort":"low",` + textFormat + `}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			captured := make(chan any, 1)
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				var body struct {
					OutputConfig any `json:"outputConfig"`
				}
				if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
					t.Error(err)
				}
				captured <- body.OutputConfig
				writeBedrockBehaviorEvent(writer)
				writeBedrockEvent(writer, "contentBlockStop", []byte(`{"contentBlockIndex":0}`))
				writeBedrockEvent(writer, "messageStop", []byte(`{"stopReason":"end_turn"}`))
			}))
			t.Cleanup(server.Close)
			request := newBedrockBehaviorRequest(t)
			request.Options = test.options
			if _, err := newBedrockBehaviorChat(t, server.URL).Call(t.Context(), request); err != nil {
				t.Fatal(err)
			}
			var want any
			if err := jsonv2.Unmarshal([]byte(test.want), &want); err != nil {
				t.Fatal(err)
			}
			if got := <-captured; !reflect.DeepEqual(got, want) {
				t.Fatalf("outputConfig = %v, want %v", got, want)
			}
		})
	}
}

func TestChatRefusesJSONOutputWithoutASchema(t *testing.T) {
	format, err := corechat.NewOutputFormat(corechat.OutputFormatJSON)
	if err != nil {
		t.Fatal(err)
	}
	request := newBedrockBehaviorRequest(t)
	request.Options.OutputFormat = &format
	if _, err := newBedrockBehaviorChat(t, "http://127.0.0.1:1").Call(t.Context(), request); !errors.Is(err, corechat.ErrUnsupportedOutputFormat) {
		t.Fatalf("Call = %v, want ErrUnsupportedOutputFormat", err)
	}
}
