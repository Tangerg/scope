package jsonschema_test

import (
	"strings"
	"testing"

	"github.com/Tangerg/scope/jsonschema"
)

type searchArguments struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

func BenchmarkTypedSchemaWireRoundTrip(b *testing.B) {
	for b.Loop() {
		schema, err := jsonschema.For[searchArguments]()
		if err != nil {
			b.Fatal(err)
		}
		restored, err := jsonschema.Parse(schema.JSON())
		if err != nil || !schema.Equal(restored) {
			b.Fatalf("wire schema differs: %v", err)
		}
	}
}

func BenchmarkValidateDocument(b *testing.B) {
	open, err := jsonschema.For[any]()
	if err != nil {
		b.Fatal(err)
	}
	const count = 1024
	array := []byte("[" + strings.Repeat("100,", count-1) + "100]")
	invalid := []byte("[" + strings.Repeat(`{"q~u/ery":42},`, 63) + `{"q~u/ery":42}]`)
	for _, test := range []struct {
		name   string
		schema jsonschema.Schema
		wire   []byte
		valid  bool
	}{
		{"boolean", jsonschema.MustParse([]byte("true")), array, true},
		{"open", open, array, true},
		{"bounded", jsonschema.MustParse([]byte(`{"type":"array","items":{"type":"integer","maximum":100}}`)), array, true},
		{"violations", jsonschema.MustParse([]byte(`{"type":"array","items":{"properties":{"q~u/ery":{"type":"string"}}}}`)), invalid, false},
	} {
		b.Run(test.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := test.schema.Validate(test.wire); (err == nil) != test.valid {
					b.Fatalf("unexpected validation: %v", err)
				}
			}
		})
	}
}

func BenchmarkExternalSchemaWireRoundTrip(b *testing.B) {
	schema := jsonschema.MustParse([]byte(`{"type":"object","properties":{"query":{"type":"string","minLength":1}},"required":["query"],"additionalProperties":false}`))
	for b.Loop() {
		restored, err := jsonschema.Parse(schema.JSON())
		if err != nil || !schema.Equal(restored) {
			b.Fatalf("wire schema differs: %v", err)
		}
	}
}
