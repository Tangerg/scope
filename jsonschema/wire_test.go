package jsonschema_test

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"
	"testing"

	validation "github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/Tangerg/scope/jsonschema"
)

type wirePerson struct {
	Name string `json:"name"`
	Age  int    `json:"age"`
}

func FuzzOpenSchemaAcceptsExactlyOneStrictDocument(f *testing.F) {
	open, err := jsonschema.For[any]()
	if err != nil {
		f.Fatal(err)
	}
	schemas := []jsonschema.Schema{open, jsonschema.MustParse([]byte("true")), jsonschema.MustParse([]byte("{}"))}
	for _, raw := range []string{`null`, `[{"x":9007199254740993}]`, `{}`, `[] []`, `{"k":1,"\u006b":0}`, `"\ud800"`, "", "\"\xff\""} {
		f.Add([]byte(raw))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		valid := jsontext.Value(raw).IsValid()
		for _, schema := range schemas {
			err := schema.Validate(raw)
			if valid != (err == nil) {
				t.Fatalf("schema %s disagreed with the JSON codec: %v", schema.JSON(), err)
			}
			if err != nil {
				detail, ok := errors.AsType[*jsonschema.ValidationError](err)
				if !ok || !errors.Is(err, jsonschema.ErrValidation) || len(detail.Reasons()) == 0 {
					t.Fatalf("missing syntax diagnostic: %v", err)
				}
			}
		}
	})
}

func TestObjectDocumentIsIndependentOfInstanceType(t *testing.T) {
	for _, raw := range []string{`{}`, `{"type":"boolean"}`, `{"type":["null","string"]}`} {
		if !jsonschema.MustParse([]byte(raw)).IsObjectDocument() {
			t.Errorf("object document was misclassified: %s", raw)
		}
	}
	for _, schema := range []jsonschema.Schema{{}, jsonschema.MustParse([]byte("true")), jsonschema.MustParse([]byte("false"))} {
		if schema.IsObjectDocument() {
			t.Errorf("not an object document: %s", schema.JSON())
		}
	}
}

type opaqueEncoding struct{}

func (opaqueEncoding) MarshalJSON() ([]byte, error) { return []byte(`{"value":true}`), nil }

func TestForRejectsUnmodeledCustomEncoding(t *testing.T) {
	for name, derive := range map[string]func() error{
		"opaque": func() error { _, err := jsonschema.For[opaqueEncoding](); return err },
		"nested": func() error {
			_, err := jsonschema.For[struct {
				Value opaqueEncoding `json:"value"`
			}]()
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := derive(); !errors.Is(err, jsonschema.ErrInvalid) {
				t.Fatalf("For error=%v", err)
			}
		})
	}
}

func TestForUsesSchemaOwnedDocumentShape(t *testing.T) {
	shape, err := jsonschema.For[jsonschema.Schema]()
	if err != nil {
		t.Fatal(err)
	}
	type declaration struct {
		Contract jsonschema.Schema `json:"contract"`
	}
	nestedShape, err := jsonschema.For[declaration]()
	if err != nil {
		t.Fatal(err)
	}
	for _, document := range []string{
		`true`, `false`, `{}`, `{"type":"integer"}`,
		`{"$defs":{"answer":{"type":"integer"}},"$ref":"#/$defs/answer"}`,
	} {
		if err := shape.Validate([]byte(document)); err != nil {
			t.Fatalf("schema document shape rejected %s: %v", document, err)
		}
		contract, parseErr := jsonschema.Parse([]byte(document))
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		encoded, marshalErr := jsonv2.Marshal(declaration{Contract: contract})
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if validateErr := nestedShape.Validate(encoded); validateErr != nil {
			t.Fatalf("nested contract rejected %s: %v", encoded, validateErr)
		}
		var restored declaration
		if decodeErr := jsonv2.Unmarshal(encoded, &restored); decodeErr != nil || !restored.Contract.Equal(contract) {
			t.Fatalf("nested schema round trip changed its contract: %s, %v", encoded, decodeErr)
		}
	}
	for _, document := range []string{`null`, `42`, `"object"`, `[]`, `[true]`} {
		if err := shape.Validate([]byte(document)); !errors.Is(err, jsonschema.ErrValidation) {
			t.Fatalf("non-schema wire shape accepted %s: %v", document, err)
		}
		if err := nestedShape.Validate([]byte(`{"contract":` + document + `}`)); !errors.Is(err, jsonschema.ErrValidation) {
			t.Fatalf("nested non-schema wire shape accepted %s: %v", document, err)
		}
	}
	retained := personSchema(t)
	value := declaration{Contract: retained}
	if err := jsonv2.Unmarshal([]byte(`{"contract":{"type":"unknown"}}`), &value); !errors.Is(err, jsonschema.ErrInvalid) || !value.Contract.Equal(retained) {
		t.Fatalf("document shape bypassed Parse's semantic validation: %v", err)
	}
}

func personSchema(t *testing.T) jsonschema.Schema {
	t.Helper()
	schema, err := jsonschema.For[wirePerson]()
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

func TestSchemaJSONRoundTrip(t *testing.T) {
	schema := personSchema(t)

	encoded, err := jsonv2.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}

	var decoded jsonschema.Schema
	if err := jsonv2.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.Valid() {
		t.Fatal("decoded Schema is not valid")
	}
	if err := decoded.Validate([]byte(`{"name":"ada","age":36}`)); err != nil {
		t.Fatalf("decoded Schema rejected a conforming value: %v", err)
	}
	if err := decoded.Validate([]byte(`{"name":"ada"}`)); err == nil {
		t.Fatal("decoded Schema accepted a value missing a required property")
	}
}

func TestZeroSchemaIsUnusable(t *testing.T) {
	var zero jsonschema.Schema
	if zero.Valid() {
		t.Fatal("zero Schema reports itself valid")
	}
	if zero.JSON() != nil {
		t.Fatalf("zero Schema returned a document: %s", zero.JSON())
	}
	if err := zero.Validate([]byte(`{}`)); !errors.Is(err, jsonschema.ErrInvalid) {
		t.Fatalf("Validate error = %v, want ErrInvalid", err)
	}
	if _, err := jsonv2.Marshal(zero); !errors.Is(err, jsonschema.ErrInvalid) {
		t.Fatalf("marshal error = %v, want ErrInvalid", err)
	}
}

func TestUnmarshalJSONRejectsInvalidDocuments(t *testing.T) {
	kept := personSchema(t)
	if err := kept.UnmarshalJSON([]byte(`{"type":"not-a-type"}`)); !errors.Is(err, jsonschema.ErrInvalid) {
		t.Fatalf("UnmarshalJSON error = %v, want ErrInvalid", err)
	}
	if err := kept.Validate([]byte(`{"name":"ada","age":36}`)); err != nil {
		t.Fatalf("failed decode replaced the receiver: %v", err)
	}
}

func TestSchemaOwnsItsCanonicalDocument(t *testing.T) {
	const canonical = `{"type":"integer"}`
	for _, input := range []string{canonical, `{ "type" : "integer" }`} {
		raw := []byte(input)
		schema, err := jsonschema.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != input {
			t.Fatalf("Parse rewrote the caller's input: %s", raw)
		}
		raw[0] = 'X'
		schema.JSON()[0] = 'Y'
		if got := string(schema.JSON()); got != canonical {
			t.Errorf("schema document = %s, want %s", got, canonical)
		}
	}
}

func TestNormalizeRejectsUnusableDocuments(t *testing.T) {
	cases := map[string][]byte{
		"empty":              nil,
		"invalid JSON":       []byte(`{`),
		"duplicate keys":     []byte(`{"type":"object","type":"array"}`),
		"invalid UTF-8":      []byte("{\"title\":\"\xff\"}"),
		"multiple documents": []byte(`{} {}`),
		"trailing garbage":   []byte(`{} x`),
		"oversized":          oversizedDocument(),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := jsonschema.Parse(raw); !errors.Is(err, jsonschema.ErrInvalid) {
				t.Fatalf("Parse error = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestParsePreservesSchemaSyntaxLocation(t *testing.T) {
	_, err := jsonschema.Parse([]byte(`{"properties":{"age":{"type":"integer","type":"string"}}}`))
	syntax, ok := errors.AsType[*jsontext.SyntacticError](err)
	if !errors.Is(err, jsonschema.ErrInvalid) || !errors.Is(err, jsontext.ErrDuplicateName) || !ok || syntax.JSONPointer != "/properties/age/type" {
		t.Fatalf("duplicate property lost its class or location: %v", err)
	}
}

func TestInstancePreservesSyntaxLocationAndNumberPrecision(t *testing.T) {
	schema, err := jsonschema.Parse([]byte(`{"properties":{"id":{"const":9007199254740993}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, contract := range []jsonschema.Schema{schema, jsonschema.MustParse([]byte("true"))} {
		err = contract.Validate([]byte(`{"data":{"id":1,"id":2}}`))
		syntax, ok := errors.AsType[*jsontext.SyntacticError](err)
		if !errors.Is(err, jsonschema.ErrValidation) || !errors.Is(err, jsontext.ErrDuplicateName) || !ok || syntax.JSONPointer != "/data/id" {
			t.Fatalf("duplicate instance key lost its class or location: %v", err)
		}
	}
	if err := schema.Validate([]byte(`{"id":9007199254740993}`)); err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate([]byte(`{"id":9007199254740992}`)); !errors.Is(err, jsonschema.ErrValidation) {
		t.Fatalf("neighboring integer matched schema const: %v", err)
	}
}

func TestValidationReasonsEscapeEachInstancePointerToken(t *testing.T) {
	schema := jsonschema.MustParse([]byte(`{"type":"array","items":{"properties":{"q~u/ery":{"type":"string"}}}}`))
	err := schema.Validate([]byte(`[{"q~u/ery":42},{"q~u/ery":false}]`))
	detail, ok := errors.AsType[*jsonschema.ValidationError](err)
	if !ok {
		t.Fatalf("missing validation reasons: %v", err)
	}
	reasons := detail.Reasons()
	if len(reasons) != 2 || !strings.HasPrefix(reasons[0], "/0/q~0u~1ery: ") || !strings.HasPrefix(reasons[1], "/1/q~0u~1ery: ") {
		t.Fatalf("invalid JSON pointers: %q", reasons)
	}
}

func TestDiagnosticsDoNotExposeCompiledConstraints(t *testing.T) {
	schema := jsonschema.MustParse([]byte(`{"type":"integer","minimum":7}`))
	err := schema.Validate([]byte("3"))
	detail, ok := errors.AsType[*jsonschema.ValidationError](err)
	if !ok || !errors.Is(err, jsonschema.ErrValidation) || len(detail.Reasons()) != 1 {
		t.Fatalf("missing minimum diagnostic: %v", err)
	}
	if _, exposed := errors.AsType[*validation.ValidationError](err); exposed {
		t.Error("instance error exposed the compiled constraint")
	}
	detail.Reasons()[0] = "changed"
	if !strings.Contains(detail.Reasons()[0], "7") {
		t.Fatalf("lost minimum diagnostic: %v", err)
	}
	_, err = jsonschema.Parse([]byte(`{"type":7}`))
	if !errors.Is(err, jsonschema.ErrInvalid) || !strings.Contains(err.Error(), "type") {
		t.Fatalf("missing schema diagnostic: %v", err)
	}
	if _, exposed := errors.AsType[*validation.SchemaValidationError](err); exposed {
		t.Error("schema error exposed the validator's metaschema")
	}
}

func oversizedDocument() []byte {
	var builder strings.Builder
	builder.WriteString(`{"title":"`)
	builder.WriteString(strings.Repeat("a", 1<<20))
	builder.WriteString(`"}`)
	return []byte(builder.String())
}

func TestValidateRejectsUndecodableValues(t *testing.T) {
	schema := personSchema(t)
	for _, raw := range []string{`{`, `{"age":1e+}`} {
		err := schema.Validate([]byte(raw))
		if _, ok := errors.AsType[*jsontext.SyntacticError](err); !ok || !errors.Is(err, jsonschema.ErrValidation) {
			t.Fatalf("Validate(%s) = %v, want a syntax and validation error", raw, err)
		}
	}
	if err := schema.Validate([]byte(`{"name":"ada","age":"36"}`)); err == nil {
		t.Fatal("Validate accepted a value with the wrong property type")
	}
}

type brokenModeler struct{}

type pointerModeler struct{}

func (*pointerModeler) JSONSchemaModel() any { return "" }

func TestForRejectsPointerOnlyWireModelMethods(t *testing.T) {
	if _, err := jsonschema.For[pointerModeler](); !errors.Is(err, jsonschema.ErrInvalid) {
		t.Fatalf("pointer-only schema model must not silently become an empty object: %v", err)
	}
}

func (brokenModeler) JSONSchemaModel() any { return nil }

type brokenModelerHolder struct {
	Value brokenModeler `json:"value"`
}

func TestForRejectsAModelerReturningNil(t *testing.T) {
	if _, err := jsonschema.For[brokenModelerHolder](); !errors.Is(err, jsonschema.ErrInvalid) {
		t.Fatalf("For error = %v, want ErrInvalid", err)
	}
}

type underivableModeler struct{}

func (underivableModeler) JSONSchemaModel() any { return make(chan int) }

type underivableModelerHolder struct {
	Value underivableModeler `json:"value"`
}

func TestForRejectsAModelerWithAnUnderivableModel(t *testing.T) {
	if _, err := jsonschema.For[underivableModelerHolder](); !errors.Is(err, jsonschema.ErrInvalid) {
		t.Fatalf("For error = %v, want ErrInvalid", err)
	}
}

func TestForRejectsTypesWithNoJSONRepresentation(t *testing.T) {
	if _, err := jsonschema.For[chan int](); !errors.Is(err, jsonschema.ErrInvalid) {
		t.Fatalf("For[chan int] error = %v, want ErrInvalid", err)
	}
	if _, err := jsonschema.For[func()](); !errors.Is(err, jsonschema.ErrInvalid) {
		t.Fatalf("For[func()] error = %v, want ErrInvalid", err)
	}
}

func TestSchemaValidationSeparatesSchemaAndValueFailures(t *testing.T) {
	if err := (jsonschema.Schema{}).Validate([]byte(`1`)); !errors.Is(err, jsonschema.ErrInvalid) {
		t.Fatalf("zero schema error = %v", err)
	}
	schema, err := jsonschema.For[int]()
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`"one"`, `{`, `1 2`, `{"a":1,"a":2}`} {
		if err := schema.Validate([]byte(raw)); !errors.Is(err, jsonschema.ErrValidation) {
			t.Fatalf("Validate(%q) error = %v", raw, err)
		}
	}
}

func TestSchemaEncodingPreservesTheValidationDomain(t *testing.T) {
	schema := jsonschema.MustParse([]byte(`{"const":9007199254740993}`))
	raw, err := jsonv2.Marshal(schema, jsontext.CanonicalizeRawInts(true))
	if err != nil {
		t.Fatal(err)
	}
	var restored jsonschema.Schema
	if err := jsonv2.Unmarshal(raw, &restored); err != nil || !restored.Equal(schema) || restored.Validate([]byte("9007199254740993")) != nil || restored.Validate([]byte("9007199254740992")) == nil {
		t.Fatalf("changed the accepted integer: %s, %v", raw, err)
	}
}
