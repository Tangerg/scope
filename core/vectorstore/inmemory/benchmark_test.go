package inmemory_test

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/inmemory"
)

func BenchmarkQuery(b *testing.B) {
	const (
		readOnly = iota
		replace
		removeMissing
	)
	for _, tc := range []struct {
		name                      string
		records, dimensions, topK int
		change                    int
	}{
		{"small", 32, 8, 5, readOnly},
		{"top10", 4096, 16, 10, readOnly},
		{"dense", 1024, 384, 10, readOnly},
		{"broad", 8192, 8, 4096, readOnly},
		{"all", 1024, 16, 1024, readOnly},
		{"mixed", 1024, 16, 10, replace},
		{"missing-delete", 1024, 16, 10, removeMissing},
	} {
		b.Run(tc.name, func(b *testing.B) {
			s, err := inmemory.NewStore(b.Context(), inmemory.StoreConfig{Space: testSpace, Dimensions: tc.dimensions})
			if err != nil {
				b.Fatal(err)
			}
			rng := rand.New(rand.NewPCG(31, 79))
			records := make([]vectorstore.Record, tc.records)
			for i := range records {
				coords := make([]float64, tc.dimensions)
				for j := range coords {
					coords[j] = rng.Float64() - .5
				}
				records[i] = vectorstore.Record{Document: &document.Document{ID: fmt.Sprintf("doc-%d", i), Text: "article"}, Values: coords}
			}
			if err := s.Upsert(b.Context(), &vectorstore.Batch{Space: testSpace, Records: records}); err != nil {
				b.Fatal(err)
			}
			q := &vectorstore.Query{Space: testSpace, Values: records[0].Values, Options: vectorstore.SearchOptions{TopK: tc.topK}}
			update := &vectorstore.Batch{Space: testSpace, Records: records[1:2]}
			b.ReportAllocs()
			for b.Loop() {
				switch tc.change {
				case replace:
					if err := s.Upsert(b.Context(), update); err != nil {
						b.Fatal(err)
					}
				case removeMissing:
					if err := s.DeleteIDs(b.Context(), []string{"missing"}); err != nil {
						b.Fatal(err)
					}
				}
				response, err := s.Query(b.Context(), q)
				if err != nil || len(response.Results) != tc.topK || response.Results[0].Document.ID != "doc-0" {
					b.Fatalf("query returned unexpected top K: %v, %v", response, err)
				}
			}
		})
	}
}
