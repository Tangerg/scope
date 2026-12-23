package elastic

import (
	"encoding/json/jsontext"
	"errors"

	"github.com/Tangerg/scope/core/vectorstore"
)

// Engine supplies what differs between Elasticsearch and OpenSearch.
type Engine interface {
	// Name is the prefix of an error.
	Name() string
	// SettingNames lists the index settings that Admit reads.
	SettingNames() []string
	// Admit checks the mapping of the embedding field and the settings. The
	// other fields are already checked.
	Admit(embedding jsontext.Value, settings IndexSettings) (Schema, error)
}

// Schema describes an index that [Engine].Admit accepted.
type Schema interface {
	Dimensions() int
	// ValidateIndexedVector checks a finite vector of Dimensions to store.
	ValidateIndexedVector(vector []float32) error
	// ValidateQueryVector checks a finite vector of Dimensions to search with.
	ValidateQueryVector(vector []float32) error
	// Score converts a native score, which is not negative.
	Score(raw float64) (vectorstore.Score, error)
	// CheckFilteredSearch returns an error if the index cannot limit a search
	// to given IDs.
	CheckFilteredSearch() error
	// NearestClause returns the members of a search body that search for
	// neighbors.
	NearestClause(neighbors Neighbors) (jsontext.Value, error)
}

// Neighbors selects the K documents nearest to Vector, among those of Filter if
// it is set.
type Neighbors struct {
	Vector []float32
	K      int
	Filter *IDFilter
}

// IDFilter is the ids query, which both engines accept as the filter of a
// search for neighbors.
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

// InnerProductScore converts a score of maximum inner product. Lucene scales a
// negative product so that its score stays positive.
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
