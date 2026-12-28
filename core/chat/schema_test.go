package chat_test

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/jsonschema"
)

func TestDerivedChatWireConstraints(t *testing.T) {
	checkWire[chat.Response](t, `{"finish_reason":"stop"}`, `{}`, `{"output":{"finish_reason":"stop"}}`, `{"finish_reason":"unknown"}`)
	checkWire[chat.ResponseDelta](t, `{"parts":[{"kind":"text","text":"x"}]}`, `{"parts":[{"kind":"unknown"}]}`)
	checkWire[chat.Request](t, `{"messages":[{"role":"user","parts":[{"kind":"text","text":"x"}]}]}`, `{"messages":[]}`, `{"messages":[{"role":"other","parts":[]}]}`)
	checkWire[chat.Options](t, `{"top_p":1,"temperature":0,"frequency_penalty":-2}`, `{"top_k":0}`, `{"top_p":1.1}`, `{"temperature":3}`, `{"frequency_penalty":-3}`)
	checkWire[chat.Usage](t, `{"input_tokens":0}`, `{"input_tokens":-1}`)
}

func checkWire[T any](t *testing.T, valid string, invalid ...string) {
	t.Helper()
	schema, err := jsonschema.For[T]()
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate([]byte(valid)); err != nil {
		t.Fatalf("rejected %s: %v", valid, err)
	}
	for _, wire := range invalid {
		if err := schema.Validate([]byte(wire)); !errors.Is(err, jsonschema.ErrValidation) {
			t.Errorf("Validate(%s) error = %v, want %v", wire, err, jsonschema.ErrValidation)
		}
	}
}
