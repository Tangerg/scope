package embedding_test

import (
	"errors"
	"math"
	"testing"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/metadata"
)

func TestOptionsAndRequest(t *testing.T) {
	if err := (embedding.Options{Model: " model "}).Validate(); err == nil {
		t.Fatal("Options accepted model with surrounding whitespace")
	}
	if _, err := embedding.NewRequest(nil); err == nil {
		t.Fatal("NewRequest accepted empty input")
	}
	if _, err := embedding.NewRequest([]string{"valid", ""}); err == nil {
		t.Fatal("NewRequest accepted an empty text entry")
	}
	if err := (*embedding.Request)(nil).Validate(); err == nil {
		t.Fatal("Validate accepted nil request")
	}
	invalid := &embedding.Request{Texts: []string{"text"}}
	invalid.Options = embedding.Options{Model: " model "}
	if err := invalid.Validate(); err == nil {
		t.Fatal("Validate accepted model with surrounding whitespace")
	}
	badDimensions := int64(0)
	invalid.Options = embedding.Options{Dimensions: &badDimensions}
	if err := invalid.Validate(); err == nil {
		t.Fatal("Validate accepted non-positive dimensions")
	}
	options := new(embedding.Options)
	if err := options.Extensions.Set("provider/value", func() {}); err == nil || !options.Extensions.IsZero() {
		t.Fatalf("failed SetExtension mutated options: %#v, %v", options.Extensions, err)
	}
	dimensions := int64(32)
	base := embedding.Options{Model: "base"}
	resolved, err := resolve(base,
		embedding.Options{Model: "override", Dimensions: &dimensions},
	)
	if err != nil || resolved.Model != "override" || *resolved.Dimensions != 32 {
		t.Fatalf("Resolve(override) = %#v, %v", resolved, err)
	}
	*resolved.Dimensions = 64
	if dimensions != 32 {
		t.Fatal("Resolve aliases override pointer state")
	}
	invalidDimensions := int64(0)
	if _, err := resolve(embedding.Options{Model: "base", Dimensions: &invalidDimensions}, embedding.Options{}); err == nil {
		t.Fatal("Resolve accepted invalid base options")
	}
}

func TestProtocolValueCopies(t *testing.T) {
	dimensions := int64(64)
	options := embedding.Options{
		Model: "base", Dimensions: &dimensions,
		Extensions: mustExtensions(t, map[string]any{"provider/region": "local"}),
	}
	clone := options.Clone()
	*clone.Dimensions = 128
	if err := clone.Extensions.Set("provider/region", "remote"); err != nil {
		t.Fatal(err)
	}
	if *options.Dimensions != 64 || mustDecode[string](t, options.Extensions, "provider/region") != "local" {
		t.Fatal("Options.Clone aliases source state")
	}
}

func mustExtensions(t *testing.T, values map[string]any) metadata.Extensions {
	t.Helper()
	var output metadata.Extensions
	for key, value := range values {
		if err := output.Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	return output
}

func mustDecode[T any](t *testing.T, values metadata.Extensions, key string) T {
	t.Helper()
	value, ok, err := values.Decode[T](key)
	if err != nil || !ok {
		t.Fatalf("metadata.Decode(%q) = %#v, %t, %v", key, value, ok, err)
	}
	return value
}

func TestProtocolConstructorsRejectInvalidValues(t *testing.T) {
	if _, err := resolve(embedding.Options{}, embedding.Options{}); !errors.Is(err, embedding.ErrInvalidOptions) {
		t.Fatalf("Resolve without a model = %v; want ErrInvalidOptions", err)
	}
	if _, err := embedding.NewOutput(nil, metadata.Map{}); err == nil {
		t.Fatal("NewOutput accepted an empty vector")
	}
	vector := []float64{1}
	output, _ := embedding.NewOutput(vector, metadata.Map{})
	vector[0] = 2
	if output.Embedding[0] != 1 {
		t.Fatal("NewOutput aliases the input vector")
	}
	if _, err := embedding.NewResponse(nil, &embedding.ResponseMetadata{}); err == nil {
		t.Fatal("NewResponse accepted no outputs")
	}
	response, _ := embedding.NewResponse([]*embedding.Output{output}, nil)
	if response.First() != output {
		t.Fatal("First did not return the first output")
	}
	if (&embedding.Response{}).First() != nil || (*embedding.Response)(nil).First() != nil {
		t.Fatal("empty response returned a output")
	}
	if _, err := embedding.NewResponse([]*embedding.Output{output}, &embedding.ResponseMetadata{Model: " padded "}); !errors.Is(err, embedding.ErrInvalidResponse) {
		t.Fatalf("NewResponse metadata error = %v, want %v", err, embedding.ErrInvalidResponse)
	}
	invalid := &embedding.Response{
		Outputs:  []*embedding.Output{{Embedding: []float64{math.NaN()}}},
		Metadata: &embedding.ResponseMetadata{},
	}
	if err := invalid.Validate(); err == nil {
		t.Fatal("Validate accepted a non-finite vector")
	}
}

func resolve(defaults, override embedding.Options) (embedding.Options, error) {
	request := &embedding.Request{Texts: []string{"text"}, Options: override}
	resolved, err := request.Resolve(defaults)
	if err != nil {
		return embedding.Options{}, err
	}
	return resolved.Options, nil
}

func TestResolveRefusesAnInvalidRequest(t *testing.T) {
	for _, request := range []*embedding.Request{nil, {}} {
		if _, err := request.Resolve(embedding.Options{Model: "model"}); !errors.Is(err, embedding.ErrInvalidRequest) {
			t.Fatalf("Resolve(%#v) error = %v", request, err)
		}
	}
}
