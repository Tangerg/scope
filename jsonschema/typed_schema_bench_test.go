package jsonschema_test

import (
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
