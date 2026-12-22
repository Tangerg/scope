package vectorstore_test

import (
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
)

func TestStoredDocumentsCarryNoMedia(t *testing.T) {
	image, err := media.NewURI("image/png", "https://example.test/a.png")
	if err != nil {
		t.Fatal(err)
	}
	illustrated := &document.Document{ID: "doc-1", Text: "caption", Media: image}
	if err := vectorstore.ValidateDocuments([]*document.Document{illustrated}); !errors.Is(err, vectorstore.ErrInvalidDocument) {
		t.Fatalf("ValidateDocuments = %v", err)
	}
	batch := &vectorstore.Batch{Space: "fixture", Records: []vectorstore.Record{{Document: illustrated, Values: []float64{1}}}}
	if err := batch.ValidateFor("fixture"); !errors.Is(err, vectorstore.ErrInvalidDocument) {
		t.Fatalf("Batch.ValidateFor = %v", err)
	}
	if err := (vectorstore.SearchResult{Document: illustrated, Score: 0.8}).Validate(); !errors.Is(err, vectorstore.ErrInvalidDocument) {
		t.Fatalf("SearchResult.Validate = %v", err)
	}
}

func TestQueryValidate(t *testing.T) {
	cases := []struct {
		name string
		req  vectorstore.Query
		ok   bool
	}{
		{"empty query", vectorstore.Query{Space: "fixture", Options: vectorstore.SearchOptions{TopK: 5}}, false},
		{"default topk", vectorstore.Query{Space: "fixture", Values: []float64{1}}, true},
		{"negative topk", vectorstore.Query{Space: "fixture", Values: []float64{1}, Options: vectorstore.SearchOptions{TopK: -1}}, false},
		{"out-of-range minscore", vectorstore.Query{Space: "fixture", Values: []float64{1}, Options: vectorstore.SearchOptions{TopK: 5, MinScore: 1.5}}, false},
		{"nan minscore", vectorstore.Query{Space: "fixture", Values: []float64{1}, Options: vectorstore.SearchOptions{TopK: 5, MinScore: vectorstore.Score(math.NaN())}}, false},
		{"unknown mode", vectorstore.Query{Space: "fixture", Values: []float64{1}, Options: vectorstore.SearchOptions{Mode: "magic"}}, false},
		{"hybrid threshold", vectorstore.Query{Space: "fixture", Values: []float64{1}, LexicalText: "hi", Options: vectorstore.SearchOptions{Mode: vectorstore.SearchModeHybrid, MinScore: 0.5}}, false},
		{"hybrid", vectorstore.Query{Space: "fixture", Values: []float64{1}, LexicalText: "hi", Options: vectorstore.SearchOptions{Mode: vectorstore.SearchModeHybrid}}, true},
		{"valid", vectorstore.Query{Space: "fixture", Values: []float64{1}, Options: vectorstore.SearchOptions{TopK: 5, MinScore: 0.5}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.req.ValidateFor("fixture")
			if tc.ok && err != nil {
				t.Fatalf("expected ok, got %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestSearchModeIsExplicitAndCapabilityChecked(t *testing.T) {
	var options vectorstore.SearchOptions
	if got := options.Mode; got != vectorstore.SearchModeSemantic {
		t.Fatalf("zero mode = %q, want semantic", got)
	}
	if options.Mode.String() != "semantic" {
		t.Fatalf("semantic string = %q", options.Mode.String())
	}
	options.Mode = vectorstore.SearchModeHybrid
	if err := options.RequireMode(vectorstore.SearchModeSemantic); !errors.Is(err, vectorstore.ErrUnsupportedSearchMode) {
		t.Fatalf("RequireMode error = %v", err)
	}
	if err := options.RequireMode(vectorstore.SearchModeSemantic, vectorstore.SearchModeHybrid); err != nil {
		t.Fatal(err)
	}
}

func TestRequireResultLimitBoundsTheEffectiveLimit(t *testing.T) {
	if err := (vectorstore.SearchOptions{}).RequireResultLimit(vectorstore.DefaultTopK); err != nil {
		t.Fatalf("default limit at the maximum: %v", err)
	}
	err := (vectorstore.SearchOptions{}).RequireResultLimit(vectorstore.DefaultTopK - 1)
	if !errors.Is(err, vectorstore.ErrInvalidOptions) || err.Error() != "vectorstore: invalid options: top K 5 exceeds the native maximum 4" {
		t.Fatalf("default limit above the maximum: %v", err)
	}
	if err := (vectorstore.SearchOptions{TopK: 11}).RequireResultLimit(10); !errors.Is(err, vectorstore.ErrInvalidOptions) {
		t.Fatalf("explicit limit above the maximum: %v", err)
	}
}

func TestSearchOptionsZeroValueUsesDefaultLimit(t *testing.T) {
	var options vectorstore.SearchOptions
	if err := options.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := options.ResultLimit(); got != vectorstore.DefaultTopK {
		t.Fatalf("ResultLimit = %d, want %d", got, vectorstore.DefaultTopK)
	}
	options.TopK = 3
	if got := options.ResultLimit(); got != 3 {
		t.Fatalf("explicit ResultLimit = %d, want 3", got)
	}
}

func TestSearchResponseValidate(t *testing.T) {
	options := vectorstore.SearchOptions{TopK: 2, MinScore: 0.5}
	first, _ := document.NewDocument("first", nil)
	second, _ := document.NewDocument("second", nil)
	first.ID = "first"
	second.ID = "second"
	valid := []vectorstore.SearchResult{{Document: first, Score: 0.9}, {Document: second, Score: 0.5}}
	if err := (&vectorstore.SearchResponse{Results: valid}).ValidateFor(options); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		results []vectorstore.SearchResult
	}{
		{name: "too many", results: append(valid, vectorstore.SearchResult{Document: &document.Document{ID: "third", Text: "third"}, Score: 0.5})},
		{name: "nil document", results: []vectorstore.SearchResult{{Score: 0.9}}},
		{name: "missing document ID", results: []vectorstore.SearchResult{{Document: &document.Document{Text: "text"}, Score: 0.9}}},
		{name: "out of range", results: []vectorstore.SearchResult{{Document: first, Score: 1.1}}},
		{name: "below threshold", results: []vectorstore.SearchResult{{Document: first, Score: 0.4}}},
		{name: "not sorted", results: []vectorstore.SearchResult{{Document: first, Score: 0.5}, {Document: second, Score: 0.9}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := (&vectorstore.SearchResponse{Results: test.results}).ValidateFor(options); err == nil {
				t.Fatal("SearchResponse.Validate accepted invalid output")
			}
		})
	}
}

func TestRequireWidthRejectsCoordinatesOfAnotherWidth(t *testing.T) {
	if err := vectorstore.RequireWidth([]float64{1, 2}, 2); err != nil {
		t.Fatalf("native width: %v", err)
	}
	err := vectorstore.RequireWidth([]float32{1}, 2)
	if !errors.Is(err, vectorstore.ErrIncompatibleSpace) || err.Error() != "vectorstore: incompatible vector space: 1 coordinates for native width 2" {
		t.Fatalf("other width: %v", err)
	}
}

func TestNarrowAdmitsOnlyRepresentableCoordinates(t *testing.T) {
	narrowed, err := vectorstore.Narrow([]float64{1.5, math.SmallestNonzeroFloat64}, 2)
	if err != nil || !slices.Equal(narrowed, []float32{1.5, 0}) {
		t.Fatalf("Narrow = %v, %v", narrowed, err)
	}
	if _, err = vectorstore.Narrow([]float64{1}, 2); !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Fatalf("other width: %v", err)
	}
	for _, values := range [][]float64{{math.MaxFloat64, 0}, {0, math.NaN()}, {}} {
		if narrowed, err = vectorstore.Narrow(values, len(values)); narrowed != nil || !errors.Is(err, vectorstore.ErrInvalidRequest) || !errors.Is(err, vector.ErrInvalidCoordinates) {
			t.Fatalf("Narrow(%v) = %v, %v", values, narrowed, err)
		}
	}
}

func TestRequireDirectionRejectsZeroVectors(t *testing.T) {
	if err := vectorstore.RequireDirection([]float64{0, math.SmallestNonzeroFloat64}); err != nil {
		t.Fatal(err)
	}
	if err := vectorstore.RequireDirection([]float32{0, 0}); !errors.Is(err, vectorstore.ErrInvalidRequest) || !errors.Is(err, vector.ErrInvalidCoordinates) {
		t.Fatalf("zero vector: %v", err)
	}
}

func TestCreateDimensionsProvisionsAndAdmitsTableWidth(t *testing.T) {
	if err := vectorstore.CreateDimensions(-1).Validate(); !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Fatalf("negative width error = %v, want ErrIncompatibleSpace", err)
	}
	if width, creates := vectorstore.CreateDimensions(0).Width(); creates || width != 0 {
		t.Fatalf("zero width = %d, %t; want an existing table", width, creates)
	}
	if width, creates := vectorstore.CreateDimensions(3).Width(); !creates || width != 3 {
		t.Fatalf("positive width = %d, %t; want creation at 3", width, creates)
	}
	if err := vectorstore.CreateDimensions(0).Admit(5); err != nil {
		t.Fatalf("open request rejected declared width: %v", err)
	}
	if err := vectorstore.CreateDimensions(3).Admit(3); err != nil {
		t.Fatalf("matching width rejected: %v", err)
	}
	if err := vectorstore.CreateDimensions(3).Admit(4); !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Fatalf("mismatched width error = %v, want ErrIncompatibleSpace", err)
	}
}
