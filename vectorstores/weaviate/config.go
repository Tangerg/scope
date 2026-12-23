package weaviate

import (
	"errors"
	"math"

	"github.com/Tangerg/scope/core/vectorstore"
)

const (
	Provider          = "weaviate"
	fieldContent      = "content"
	fieldMetadata     = "metadata"
	fieldTerms        = "metadataTerms"
	vectorName        = "embedding"
	distanceCosine    = "cosine"
	distanceDot       = "dot"
	distanceL2Squared = "l2-squared"
	distanceHamming   = "hamming"
	distanceManhattan = "manhattan"
)

var documentProperties = []string{fieldContent, fieldMetadata, fieldTerms}

type StoreConfig struct {
	Client     *Client
	Collection string
	Space      vectorstore.SpaceID
	// HybridAlpha is the alpha of a hybrid search, from 0 to 1. Nil selects the
	// default of Weaviate.
	HybridAlpha *float32
}

func (s StoreConfig) Validate() error {
	if !validCollectionName(s.Collection) {
		return ErrMissingCollection
	}
	if err := s.Space.Validate(); err != nil {
		return err
	}
	if s.HybridAlpha != nil && (math.IsNaN(float64(*s.HybridAlpha)) || *s.HybridAlpha < 0 || *s.HybridAlpha > 1) {
		return errors.New("weaviate: HybridAlpha must be finite and in [0,1]")
	}
	return s.Client.validate()
}
