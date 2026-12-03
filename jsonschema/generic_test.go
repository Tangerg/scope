package jsonschema_test

import (
	jsonv2 "encoding/json/v2"
	"reflect"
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

func TestDefinitionSourceIdentifiesRealGenericDeclarations(t *testing.T) {
	type root struct {
		Chat   genericValue[chat.Output]   `json:"chat"`
		Speech genericValue[speech.Output] `json:"speech"`
	}
	schema, err := jsonschema.For[root]()
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Definitions map[string]any `json:"$defs"`
	}
	if err := jsonv2.Unmarshal(schema.JSON(), &document); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for _, typ := range []reflect.Type{reflect.TypeFor[genericValue[chat.Output]](), reflect.TypeFor[genericValue[speech.Output]]()} {
		want[typ.PkgPath()+" "+typ.Name()] = true
	}
	for key := range document.Definitions {
		if pkg, name, ok := jsonschema.DefinitionSource(key); ok {
			delete(want, pkg+" "+name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing source identities: %v", want)
	}
	if _, _, ok := jsonschema.DefinitionSource("application.schema"); ok {
		t.Fatal("claimed application definition")
	}
}
