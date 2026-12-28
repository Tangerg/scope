package embedding_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/metadata"
)

func outputs(t *testing.T, vectors ...[]float64) []*embedding.Output {
	t.Helper()
	built := make([]*embedding.Output, 0, len(vectors))
	for _, vector := range vectors {
		output, err := embedding.NewOutput(vector, metadata.Map{})
		if err != nil {
			t.Fatal(err)
		}
		built = append(built, output)
	}
	return built
}

func TestValidateForRequiresOneOutputPerInput(t *testing.T) {
	t.Parallel()

	request, err := embedding.NewRequest([]string{"first", "second", "third"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range []struct {
		name    string
		vectors [][]float64
		want    error
	}{
		{name: "one per input", vectors: [][]float64{{1, 0}, {0, 1}, {1, 1}}},
		{name: "one short", vectors: [][]float64{{1, 0}, {0, 1}}, want: embedding.ErrInvalidResponse},
		{name: "one extra", vectors: [][]float64{{1, 0}, {0, 1}, {1, 1}, {0, 0}}, want: embedding.ErrInvalidResponse},
	} {
		t.Run(sample.name, func(t *testing.T) {
			response := &embedding.Response{
				Outputs:  outputs(t, sample.vectors...),
				Metadata: &embedding.ResponseMetadata{Model: "model"},
			}
			if err := response.ValidateFor(request); !errors.Is(err, sample.want) {
				t.Fatalf("ValidateFor() = %v, want %v", err, sample.want)
			}
		})
	}
}

func TestValidateForRejectsMalformedValuesWithMatchingCounts(t *testing.T) {
	validRequest := &embedding.Request{Texts: []string{"input"}}
	validResponse := &embedding.Response{Outputs: outputs(t, []float64{1})}
	for _, test := range []struct {
		name     string
		request  *embedding.Request
		response *embedding.Response
		want     error
	}{
		{"empty input", &embedding.Request{Texts: []string{""}}, validResponse, embedding.ErrInvalidRequest},
		{"empty vector", validRequest, &embedding.Response{Outputs: []*embedding.Output{{}}}, embedding.ErrInvalidResponse},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.response.ValidateFor(test.request); !errors.Is(err, test.want) {
				t.Fatalf("ValidateFor = %v, want %v", err, test.want)
			}
		})
	}
}

func TestPlaceOutputRejectsInvalidVectorWithoutClaimingPosition(t *testing.T) {
	placed := make([]*embedding.Output, 1)
	if err := embedding.PlaceOutput(placed, 0, nil, metadata.Map{}); !errors.Is(err, embedding.ErrInvalidResponse) {
		t.Fatalf("PlaceOutput = %v, want ErrInvalidResponse", err)
	}
	if placed[0] != nil {
		t.Fatal("rejected vector claimed an output position")
	}
	if err := embedding.PlaceOutput(placed, 0, []float64{1}, metadata.Map{}); err != nil {
		t.Fatalf("valid replacement: %v", err)
	}
}

func TestPlaceOutputRestoresRequestOrder(t *testing.T) {
	t.Parallel()

	placed := make([]*embedding.Output, 3)
	for _, item := range []struct {
		index  int
		vector []float64
	}{
		{index: 2, vector: []float64{3}},
		{index: 0, vector: []float64{1}},
		{index: 1, vector: []float64{2}},
	} {
		if err := embedding.PlaceOutput(placed, item.index, item.vector, metadata.Map{}); err != nil {
			t.Fatalf("PlaceOutput(%d) = %v, want nil", item.index, err)
		}
	}
	for index, output := range placed {
		if want := float64(index + 1); output.Embedding[0] != want {
			t.Fatalf("placed[%d] = %v, want %v", index, output.Embedding[0], want)
		}
	}
}

func TestPlaceOutputRejectsPositionsTheRequestCannotHold(t *testing.T) {
	t.Parallel()

	for _, sample := range []struct {
		name  string
		place []int
	}{
		{name: "negative", place: []int{-1}},
		{name: "past the end", place: []int{2}},
		{name: "repeated", place: []int{0, 0}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			placed := make([]*embedding.Output, 2)
			last := len(sample.place) - 1
			for _, index := range sample.place[:last] {
				if err := embedding.PlaceOutput(placed, index, []float64{1}, metadata.Map{}); err != nil {
					t.Fatal(err)
				}
			}
			if err := embedding.PlaceOutput(placed, sample.place[last], []float64{1}, metadata.Map{}); !errors.Is(err, embedding.ErrInvalidResponse) {
				t.Fatalf("PlaceOutput(%d) = %v, want %v", sample.place[last], err, embedding.ErrInvalidResponse)
			}
		})
	}
}

func TestUnansweredInputFailsWhenTheResponseIsBuilt(t *testing.T) {
	t.Parallel()

	placed := make([]*embedding.Output, 3)
	if err := embedding.PlaceOutput(placed, 0, []float64{1}, metadata.Map{}); err != nil {
		t.Fatal(err)
	}
	if err := embedding.PlaceOutput(placed, 2, []float64{3}, metadata.Map{}); err != nil {
		t.Fatal(err)
	}
	_, err := embedding.NewResponse(placed, &embedding.ResponseMetadata{Model: "model"})
	if err == nil || !strings.Contains(err.Error(), "outputs[1]") {
		t.Fatalf("NewResponse() = %v, want an error naming outputs[1]", err)
	}
}

func TestRequestCloneIsIndependent(t *testing.T) {
	var missing *embedding.Request
	if missing.Clone() != nil {
		t.Fatal("cloning a nil request produced a request")
	}
	original := &embedding.Request{Texts: []string{"source"}, Options: embedding.Options{Dimensions: new(int64(1))}}
	cloned := original.Clone()
	cloned.Texts[0] = "other"
	*cloned.Options.Dimensions = 2
	if original.Texts[0] != "source" || *original.Options.Dimensions != 1 {
		t.Fatal("clone changed the original request")
	}
}
