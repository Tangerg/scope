package tool_test

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

type digestInput struct {
	Data [2]byte `json:"data"`
}

func TestByteArrayToolAdmitsInputAndOutput(t *testing.T) {
	fn, err := tool.NewFunc(tool.FuncConfig{Name: "digest", Effect: tool.EffectSafe}, func(_ context.Context, in digestInput) (string, error) { return "done", nil })
	if err != nil {
		t.Fatal(err)
	}
	binding, err := tool.Bind(fn)
	if err != nil {
		t.Fatal(err)
	}
	_, base64Err := binding.Contract().Prepare(tool.Request{Name: "digest", Arguments: `{"data":"AQI="}`}, tool.Admission{})
	_, arrayErr := binding.Contract().Prepare(tool.Request{Name: "digest", Arguments: `{"data":[1,2]}`}, tool.Admission{})
	if base64Err != nil || arrayErr == nil {
		t.Fatalf("expected base64 admission and numeric-array rejection, base64=%v array=%v", base64Err, arrayErr)
	}
	outFn, err := tool.NewFunc(tool.FuncConfig{Name: "make_digest", Effect: tool.EffectSafe}, func(_ context.Context, _ struct{}) (digestInput, error) { return digestInput{Data: [2]byte{1, 2}}, nil })
	if err != nil {
		t.Fatal(err)
	}
	outBinding, err := tool.Bind(outFn)
	if err != nil {
		t.Fatal(err)
	}
	invocation, err := outBinding.Contract().Prepare(tool.Request{Name: "make_digest", Arguments: `{}`}, tool.Admission{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = outBinding.Call(context.Background(), invocation)
	if err != nil {
		t.Fatalf("valid byte-array output rejected: %v", err)
	}
}

type EmbeddedText struct {
	ID    string `json:"id"`
	Value string `json:"value,omitempty"`
}

func TestEmbeddedToolContractAdmitsTheActualWire(t *testing.T) {
	type input struct {
		Value EmbeddedText `json:",embed"`
	}
	function, err := tool.NewFunc(tool.FuncConfig{Name: "embedded", Effect: tool.EffectSafe}, func(_ context.Context, value input) (string, error) { return value.Value.ID, nil })
	if err != nil {
		t.Fatal(err)
	}
	binding, err := tool.Bind(function)
	if err != nil {
		t.Fatal(err)
	}
	invocation, err := binding.Contract().Prepare(tool.Request{Name: "embedded", Arguments: `{"id":"chosen"}`}, tool.Admission{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := binding.Call(t.Context(), invocation)
	if err != nil {
		t.Fatal(err)
	}
	text, ok := result.Output.Text()
	if !ok || text != "chosen" {
		t.Fatalf("wrong tool output: %#v", result)
	}
	if _, err := binding.Contract().Prepare(tool.Request{Name: "embedded", Arguments: `{"Value":{"id":"chosen"}}`}, tool.Admission{}); err == nil {
		t.Fatal("tool admitted the obsolete nested layout")
	}
	var decoded input
	if err := jsonv2.Unmarshal([]byte(`{"id":"chosen"}`), &decoded); err != nil || !reflect.DeepEqual(decoded, input{Value: EmbeddedText{ID: "chosen"}}) {
		t.Fatalf("codec changed the projected value: %#v, %v", decoded, err)
	}
}

type formattedBytes struct {
	Data []byte `json:"data,format:array"`
}

func TestSignatureRejectsUnmodeledFieldFormats(t *testing.T) {
	if _, err := tool.NewSignature[formattedBytes, string](); !errors.Is(err, jsonschema.ErrUnsupportedFormatTag) {
		t.Fatalf("input format established a signature: %v", err)
	}
	if _, err := tool.NewSignature[struct{}, formattedBytes](); !errors.Is(err, jsonschema.ErrUnsupportedFormatTag) {
		t.Fatalf("output format established a signature: %v", err)
	}
}

func TestIPAddressToolAdmitsAndPreservesBothFamilies(t *testing.T) {
	type input struct {
		Address net.IP `json:"address"`
	}
	function, err := tool.NewFunc(tool.FuncConfig{Name: "address", Effect: tool.EffectSafe}, func(_ context.Context, value input) (input, error) {
		return value, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := tool.Bind(function)
	if err != nil {
		t.Fatal(err)
	}
	for _, arguments := range []string{`{"address":"192.0.2.7"}`, `{"address":"2001:db8::7"}`, `{"address":""}`} {
		invocation, prepareErr := binding.Contract().Prepare(tool.Request{Name: "address", Arguments: arguments}, tool.Admission{})
		if prepareErr != nil {
			t.Fatalf("valid address rejected before call: %s, %v", arguments, prepareErr)
		}
		result, callErr := binding.Call(t.Context(), invocation)
		if callErr != nil || string(result.Output.Details) != arguments {
			t.Fatalf("address changed during tool round trip: %s, %v", result.Output.Details, callErr)
		}
	}
}

type promotedRootConstraint struct{}

func (promotedRootConstraint) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{
		"value": {MinLength: new(uint64(3))},
	}}
}

type namedToolWire struct {
	Value string `json:"value" jsonschema:"pattern=^[a-z]+$"`
}

type namedToolModel namedToolWire

func (namedToolModel) JSONSchemaModel() any { return namedToolWire{} }

func (namedToolModel) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{
		"value": {MinLength: new(uint64(3))},
	}}
}

func (n namedToolModel) MarshalJSON() ([]byte, error) { return jsonv2.Marshal(namedToolWire(n)) }

func (n *namedToolModel) UnmarshalJSON(data []byte) error {
	return jsonv2.Unmarshal(data, (*namedToolWire)(n))
}

type anonymousWireToolModel namedToolWire

func (anonymousWireToolModel) JSONSchemaModel() any {
	return struct {
		promotedRootConstraint `json:"-"`
		namedToolWire
	}{}
}

func (anonymousWireToolModel) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{
		"value": {MaxLength: new(uint64(4))},
	}}
}

func (a anonymousWireToolModel) MarshalJSON() ([]byte, error) {
	return jsonv2.Marshal(namedToolWire(a))
}

func (a *anonymousWireToolModel) UnmarshalJSON(data []byte) error {
	return jsonv2.Unmarshal(data, (*namedToolWire)(a))
}

type chainedToolModel namedToolModel

func (chainedToolModel) JSONSchemaModel() any { return namedToolModel{} }

func (chainedToolModel) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{
		"value": {MaxLength: new(uint64(4))},
	}}
}

func (c chainedToolModel) MarshalJSON() ([]byte, error) { return jsonv2.Marshal(namedToolModel(c)) }

func (c *chainedToolModel) UnmarshalJSON(data []byte) error {
	return jsonv2.Unmarshal(data, (*namedToolModel)(c))
}

type anonymousChainToolModel chainedToolModel

func (anonymousChainToolModel) JSONSchemaModel() any { return struct{ chainedToolModel }{} }

func (anonymousChainToolModel) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{
		"value": {MinLength: new(uint64(4))},
	}}
}

func (a anonymousChainToolModel) MarshalJSON() ([]byte, error) {
	return jsonv2.Marshal(chainedToolModel(a))
}

func (a *anonymousChainToolModel) UnmarshalJSON(data []byte) error {
	return jsonv2.Unmarshal(data, (*chainedToolModel)(a))
}

func assertModeledToolInput[T any](t *testing.T, call func(context.Context, T) (string, error)) {
	t.Helper()
	function, err := tool.NewFunc(tool.FuncConfig{Name: "modeled", Effect: tool.EffectSafe}, call)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := tool.Bind(function)
	if err != nil {
		t.Fatal(err)
	}
	invocation, err := binding.Contract().Prepare(tool.Request{Name: "modeled", Arguments: `{"value":"good"}`}, tool.Admission{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := binding.Call(t.Context(), invocation)
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := result.Output.Text(); !ok || value != "good" {
		t.Fatalf("model wire representation did not reach the tool: %#v", result)
	}
	for _, arguments := range []string{`{"value":"no"}`, `{"value":"large"}`, `{"value":"LOUD"}`, `{"value":"good","extra":true}`} {
		if _, err := binding.Contract().Prepare(tool.Request{Name: "modeled", Arguments: arguments}, tool.Admission{}); err == nil {
			t.Fatalf("model chain lost a constraint for %s", arguments)
		}
	}
}

func TestNamedModelChainsRemainUsableAsToolInputs(t *testing.T) {
	assertModeledToolInput(t, func(_ context.Context, input chainedToolModel) (string, error) {
		return input.Value, nil
	})
}

func TestModelerRetainsAnonymousWireConstraints(t *testing.T) {
	assertModeledToolInput(t, func(_ context.Context, input anonymousWireToolModel) (string, error) {
		return input.Value, nil
	})
}

func TestAnonymousModelChainsRetainEveryDomainConstraint(t *testing.T) {
	assertModeledToolInput(t, func(_ context.Context, input anonymousChainToolModel) (string, error) {
		return input.Value, nil
	})
	shape, err := jsonschema.For[anonymousChainToolModel]()
	if err != nil {
		t.Fatal(err)
	}
	if err := shape.Validate([]byte(`{"value":"mid"}`)); !errors.Is(err, jsonschema.ErrValidation) {
		t.Fatalf("the outermost owner lost its refinement around the anonymous wire model: %v", err)
	}
}

func TestDurationSignatureRejectsMissingDefaultCodec(t *testing.T) {
	_, err := tool.NewFunc(tool.FuncConfig{Name: "duration", Effect: tool.EffectSafe}, func(_ context.Context, _ struct {
		Delay time.Duration `json:"delay"`
	}) (string, error) {
		return "done", nil
	})
	if err == nil {
		t.Fatal("signature published a duration without a default JSON codec")
	}
}
