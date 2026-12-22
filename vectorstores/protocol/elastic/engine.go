package elastic

import (
	"encoding/json/jsontext"
	"errors"

	"github.com/Tangerg/scope/core/vectorstore"
)

// Engine is what distinguishes one Elastic-protocol search engine: how it
// declares an embedding field and which settings can change stored facts or
// results. Store owns the record layout, namespace, ingest path and result
// window.
type Engine interface {
	// Name prefixes errors that only this engine's index can produce.
	Name() string
	// SettingNames lists the index settings Admit reads.
	SettingNames() []string
	// Admit derives the schema of an index whose record layout Store has
	// already admitted.
	Admit(embedding jsontext.Value, settings IndexSettings) (Schema, error)
}

// Schema holds the rules the engine admitted for one concrete index. Store
// uses it for the lifetime of that binding.
type Schema interface {
	// Dimensions is the width of every vector the index holds.
	Dimensions() int
	// ValidateIndexedVector checks what the engine refuses in a finite vector of
	// this width that the index stores or returns.
	ValidateIndexedVector(vector []float32) error
	// ValidateQueryVector checks the same for a vector the index searches with.
	ValidateQueryVector(vector []float32) error
	// Score projects a nonnegative native score into Core's normalized score.
	Score(raw float64) (vectorstore.Score, error)
	// CheckFilteredSearch reports why the index cannot restrict nearest
	// neighbors to a candidate set, before any native request.
	CheckFilteredSearch() error
	// SearchSyntax encodes the engine's members of a search body: a _source
	// projection that returns complete stored records and, when neighbors is
	// set, the nearest-neighbor clause.
	SearchSyntax(neighbors *Neighbors) (jsontext.Value, error)
}

// Neighbors asks for the K records nearest to Vector, restricted to Filter when
// it is set.
type Neighbors struct {
	Vector []float32
	K      int
	Filter *IDFilter
}

// IDFilter is the ids query both engines accept as a nearest-neighbor filter.
type IDFilter struct {
	IDs struct {
		Values []string `json:"values"`
	} `json:"ids"`
}

func newIDFilter(ids []string) *IDFilter {
	filter := new(IDFilter)
	filter.IDs.Values = ids
	return filter
}

// InnerProductScore inverts the scale Lucene applies to a maximum inner product
// so that a native score is never negative.
func InnerProductScore(raw float64) (vectorstore.Score, error) {
	if raw == 0 {
		return 0, errors.New("elastic: native inner product score is zero")
	}
	product := raw - 1
	if raw < 1 {
		product = 1 - 1/raw
	}
	return vectorstore.ScoreFromInnerProduct(product), nil
}
