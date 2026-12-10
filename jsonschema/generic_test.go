package jsonschema_test

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/internal/fixture/chat"
	"github.com/Tangerg/scope/jsonschema/internal/fixture/speech"
)

type genericValue[T any] struct {
	Value T `json:"value"`
}

type genericNode[T any] struct {
	Value T               `json:"value"`
	Next  *genericNode[T] `json:"next,omitempty"`
}

func TestForResolvesNestedGenericDefinitions(t *testing.T) {
	type payload struct {
		Message genericValue[chat.Message] `json:"message"`
	}
	schema, err := jsonschema.For[payload]()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := jsonv2.Marshal(payload{Message: genericValue[chat.Message]{Value: chat.Message{Role: "user", Text: "question"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(encoded); err != nil {
		t.Fatalf("derived schema rejected nested generic wire %s: %v", encoded, err)
	}
	if err := schema.Validate([]byte(`{"message":{"value":17}}`)); err == nil {
		t.Fatal("nested generic schema lost its value constraint")
	}
}

func TestForKeepsGenericArgumentPackageIdentity(t *testing.T) {
	type payload struct {
		Chat   genericValue[chat.Output]   `json:"chat"`
		Speech genericValue[speech.Output] `json:"speech"`
	}
	schema, err := jsonschema.For[payload]()
	if err != nil {
		t.Fatal(err)
	}
	value := payload{
		Chat: genericValue[chat.Output]{Value: chat.Output{
			Message:      &chat.Message{Role: "assistant", Text: "answer"},
			FinishReason: "stop",
		}},
		Speech: genericValue[speech.Output]{Value: speech.Output{MIME: "audio/mpeg", Audio: []byte("audio")}},
	}
	encoded, err := jsonv2.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(encoded); err != nil {
		t.Fatalf("derived schema conflated same-named generic arguments in %s: %v", encoded, err)
	}
}

func TestForResolvesRecursiveGenericDefinitions(t *testing.T) {
	schema, err := jsonschema.For[genericNode[chat.Message]]()
	if err != nil {
		t.Fatal(err)
	}
	value := genericNode[chat.Message]{
		Value: chat.Message{Role: "user", Text: "question"},
		Next: &genericNode[chat.Message]{
			Value: chat.Message{Role: "assistant", Text: "answer"},
		},
	}
	encoded, err := jsonv2.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(encoded); err != nil {
		t.Fatalf("derived schema rejected recursive generic wire %s: %v", encoded, err)
	}
}

func TestForPublishesACompactModelSchema(t *testing.T) {
	type input struct {
		Chat   genericValue[chat.Output]   `json:"chat"`
		Speech genericValue[speech.Output] `json:"speech"`
		Limit  int64                       `json:"limit" jsonschema:"minimum=1"`
		Small  int8                        `json:"small" jsonschema:"maximum=1000"`
	}
	schema, err := jsonschema.For[input]()
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Properties  map[string]map[string]any `json:"properties"`
		Definitions map[string]any            `json:"$defs"`
	}
	if err := jsonv2.Unmarshal(schema.JSON(), &document); err != nil {
		t.Fatal(err)
	}
	want := []string{"Message", "chat.Output", "genericValue_chat.Output", "genericValue_speech.Output", "speech.Output"}
	if got := slices.Sorted(maps.Keys(document.Definitions)); !slices.Equal(got, want) {
		t.Fatalf("definitions = %v, want %v in %s", got, want, schema.JSON())
	}
	bounds := map[string]map[string]any{
		"limit": {"type": "integer", "minimum": 1.0, "maximum": 9223372036854775807.0},
		"small": {"type": "integer", "minimum": -128.0, "maximum": 127.0},
	}
	for name, want := range bounds {
		if got := document.Properties[name]; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %v, want %v", name, got, want)
		}
	}
	const instance = `{"chat":{"value":{"message":{"role":"assistant","text":"answer"},"finish_reason":"stop"}},"speech":{"value":{"mime":"audio/mpeg","audio":null}},"limit":1,"small":%d}`
	if err := schema.Validate(fmt.Appendf(nil, instance, 127)); err != nil {
		t.Fatalf("compact schema rejected a valid instance: %v", err)
	}
	if err := schema.Validate(fmt.Appendf(nil, instance, 128)); err == nil {
		t.Fatal("a wider field tag admitted a value the machine type cannot hold")
	}
}
