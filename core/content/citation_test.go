package content_test

import (
	jsonv2 "encoding/json/v2"
	"testing"

	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/jsonschema"
)

func TestCitationSourceSchemaDiscriminatesURIAndOpaqueReference(t *testing.T) {
	schema, err := jsonschema.For[content.CitationSource]()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		kind  content.CitationSourceKind
		value string
		valid bool
	}{
		{content.CitationSourceURI, "file:///文档#part", true},
		{content.CitationSourceURI, "https://a]", false},
		{content.CitationSourceReference, "https://a]", true},
		{content.CitationSourceReference, "", false},
	} {
		source := content.CitationSource{Kind: test.kind, Value: test.value}
		raw, err := jsonv2.Marshal(source)
		if err != nil {
			t.Fatal(err)
		}
		if direct, compiled := source.Validate() == nil, schema.Validate(raw) == nil; direct != test.valid || compiled != test.valid {
			t.Fatalf("%s: direct=%t, schema=%t, want %t", raw, direct, compiled, test.valid)
		}
	}
}
