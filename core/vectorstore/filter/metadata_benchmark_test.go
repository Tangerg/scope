package filter_test

import (
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func BenchmarkDocumentMetadata(b *testing.B) {
	for _, count := range []int{1, 32, 256} {
		b.Run(fmt.Sprintf("keys%d", count), func(b *testing.B) {
			var fields metadata.Map
			for n := range count {
				if err := fields.Set(fmt.Sprintf("entry%d", n), map[string]any{"enabled": true, "index": n, "scope": "training", "sources": []string{"a", "b"}}); err != nil {
					b.Fatal(err)
				}
			}
			doc := &document.Document{ID: "one", Text: "original", Metadata: fields}
			pred := filter.And(filter.EQ(filter.Index("entry0", "scope"), "training"), filter.EQ(filter.Index("entry0", "enabled"), true))
			b.Run("filter", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if matched, err := filter.Match(pred, doc.Metadata); err != nil || !matched {
						b.Fatalf("filter = %t, %v", matched, err)
					}
				}
			})
			b.Run("snapshot", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					snapshot := doc.Clone()
					if err := snapshot.Validate(); err != nil {
						b.Fatal(err)
					}
				}
			})
			var patch metadata.Map
			if err := patch.Set("last", true); err != nil {
				b.Fatal(err)
			}
			b.Run("update", func(b *testing.B) {
				dst := fields.Clone()
				b.ReportAllocs()
				for b.Loop() {
					dst.Merge(patch)
				}
				if on, present, err := dst.Decode[bool]("last"); !on || !present || err != nil {
					b.Fatalf("value=%v, present=%v, err=%v", on, present, err)
				}
			})
		})
	}
}
