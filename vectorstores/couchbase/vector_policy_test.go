package couchbase

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

func TestNativeVectorDomainAtEveryBoundary(t *testing.T) {
	for _, metric := range []Similarity{SimilarityCosine, SimilarityL2Norm, SimilarityDotProduct} {
		t.Run(metric.String(), func(t *testing.T) {
			for _, test := range []struct {
				name       string
				values     []float64
				want       error
				cosineOnly bool
			}{
				{name: "float32 boundary", values: []float64{math.MaxFloat32, -math.MaxFloat32}},
				{name: "float64 precision", values: []float64{math.Nextafter(1, 2), 0}},
				{name: "small positive norm", values: []float64{1e-160, 0}},
				{name: "positive overflow", values: []float64{math.Nextafter(math.MaxFloat32, math.Inf(1)), 0}, want: vectorstore.ErrInvalidRequest},
				{name: "negative overflow", values: []float64{math.Nextafter(-math.MaxFloat32, math.Inf(-1)), 0}, want: vectorstore.ErrInvalidRequest},
				{name: "zero", values: []float64{0, 0}, want: vectorstore.ErrInvalidRequest, cosineOnly: true},
				{name: "squared norm underflow", values: []float64{1e-200, 0}, want: vectorstore.ErrInvalidRequest, cosineOnly: true},
				{name: "dimension", values: []float64{1}, want: vectorstore.ErrIncompatibleSpace},
			} {
				t.Run(test.name, func(t *testing.T) {
					policy := vectorPolicy{dimensions: 2, similarity: metric}
					doc := &document.Document{ID: "later", Text: "text"}
					encoded, err := encodeStoredDocument(doc, test.values, policy)
					want := test.want
					if test.cosineOnly && metric != SimilarityCosine {
						want = nil
					}
					if want == nil {
						if err != nil {
							t.Fatalf("valid native vector rejected: %v", err)
						}
						var wire storedDocument
						if err := jsonv2.Unmarshal(encoded, &wire); err != nil {
							t.Fatal(err)
						}
						if !slices.Equal(wire.Embedding, test.values) {
							t.Fatal("native admission changed coordinate values")
						}
						return
					}
					store := &Store{space: "s", vectors: policy}
					batch := &vectorstore.Batch{Space: "s", Records: []vectorstore.Record{
						{Document: &document.Document{ID: "valid", Text: "text"}, Values: append([]float64{1}, make([]float64, len(test.values)-1)...)},
						{Document: doc, Values: test.values},
					}}
					if err := store.Upsert(t.Context(), batch); !errors.Is(err, want) {
						t.Fatalf("invalid record reached publication: %v", err)
					}
					query := &vectorstore.Query{Space: "s", Values: test.values}
					budget := vectorstore.ScanBudget{MaxRecords: 10, MaxBytes: 1 << 20, Timeout: time.Second}
					if result, err := store.QueryByScan(t.Context(), query, budget); result != nil || !errors.Is(err, want) {
						t.Fatalf("invalid query reached collection I/O: %v", err)
					}
				})
			}
		})
	}
}
