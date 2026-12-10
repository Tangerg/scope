package tool_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

func TestDefinitionDecodingRejectsInvalidSchemas(t *testing.T) {
	const objectSchema = `{"type":"object"}`
	tests := []struct {
		name   string
		input  string
		output string
	}{
		{name: "invalid property type", input: `{"type":"object","properties":{"x":{"type":"nonsense"}}}`},
		{name: "invalid keyword value", input: `{"type":"object","required":"x"}`},
		{name: "unresolved local reference", input: `{"type":"object","properties":{"x":{"$ref":"#/$defs/missing"}}}`},
		{name: "external reference", input: `{"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema"}}}`},
		{name: "invalid output type", input: objectSchema, output: `{"type":"nonsense"}`},
		{name: "invalid output property", input: objectSchema, output: `{"type":"object","properties":{"x":{"minimum":"zero"}}}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			wire := `{"name":"lookup","input_schema":` + test.input
			if test.output != "" {
				wire += `,"output_schema":` + test.output
			}
			original := tool.Definition{Name: "original", InputSchema: jsonschema.MustParse([]byte(objectSchema))}
			decoded := original
			if err := jsonv2.Unmarshal([]byte(wire+"}"), &decoded); !errors.Is(err, tool.ErrInvalidDefinition) || !errors.Is(err, jsonschema.ErrInvalid) {
				t.Fatalf("Unmarshal error = %v, want invalid definition and schema", err)
			}
			if decoded.Name != original.Name || !decoded.InputSchema.Equal(original.InputSchema) || decoded.OutputSchema.Valid() {
				t.Fatalf("invalid definition changed receiver: %+v", decoded)
			}
		})
	}
}

func TestDefinitionAcceptsSelfContainedSchemaContracts(t *testing.T) {
	definition := tool.Definition{
		Name:         "lookup",
		InputSchema:  jsonschema.MustParse(json.RawMessage(`{"type":"object","$defs":{"identifier":{"type":"integer","minimum":9007199254740993}},"properties":{"id":{"$ref":"#/$defs/identifier"}},"required":["id"],"additionalProperties":false}`)),
		OutputSchema: jsonschema.MustParse(json.RawMessage("true")),
	}
	if err := definition.Validate(); err != nil {
		t.Fatal(err)
	}
	binding, err := tool.Bind(definitionTool{definition: definition})
	if err != nil {
		t.Fatal(err)
	}
	for _, arguments := range []string{`{"id":9007199254740993}`, `{"id":9223372036854775807}`} {
		if _, err := binding.Contract().Prepare(tool.Request{Name: definition.Name, Arguments: arguments}, tool.Admission{}); err != nil {
			t.Fatalf("Prepare(%s): %v", arguments, err)
		}
	}
	if _, err := binding.Contract().Prepare(tool.Request{Name: definition.Name, Arguments: `{"id":9007199254740992}`}, tool.Admission{}); !errors.Is(err, tool.ErrInvalidInvocation) {
		t.Fatalf("Prepare rounded lower bound error = %v", err)
	}
}
