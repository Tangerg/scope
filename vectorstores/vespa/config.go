package vespa

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/httpguard"
)

const (
	Provider                = "vespa"
	DefaultContentField     = "content"
	DefaultEmbeddingField   = "embedding"
	DefaultQueryTensorName  = "q"
	DefaultMaxResponseBytes = int64(16 * 1024 * 1024)
)

type StoreConfig struct {
	BaseURL         string
	SchemaName      string
	Namespace       string
	ContentField    string
	EmbeddingField  string
	QueryTensorName string
	// RankingProfile names a rank profile whose relevance is closeness(field,
	// EmbeddingField) alone.
	RankingProfile string
	Space          vectorstore.SpaceID
	Dimensions     int
	// HTTPClient is that of [httpguard.Config].
	HTTPClient       *http.Client
	MaxResponseBytes int64
}

func (s StoreConfig) Validate() error {
	s.applyDefaults()
	if _, err := httpguard.ParseBaseURL(s.BaseURL); err != nil {
		return errors.New("vespa: BaseURL must be an absolute HTTP URL without credentials, query, or fragment")
	}
	if s.RankingProfile == "" {
		return errors.New("vespa: RankingProfile is required")
	}
	if err := s.Space.Validate(); err != nil {
		return err
	}
	if s.Dimensions < 1 {
		return errors.New("vespa: positive Dimensions required")
	}
	if s.MaxResponseBytes < 0 {
		return errors.New("vespa: MaxResponseBytes must not be negative")
	}
	if err := (schemaFields{content: s.ContentField, embedding: s.EmbeddingField}).validate(); err != nil {
		return err
	}
	for _, field := range []struct{ name, value string }{
		{"SchemaName", s.SchemaName}, {"Namespace", s.Namespace},
		{"QueryTensorName", s.QueryTensorName}, {"RankingProfile", s.RankingProfile},
	} {
		if err := identifier(field.value).validate(field.name); err != nil {
			return fmt.Errorf("vespa: config: %w", err)
		}
	}
	return nil
}

func (s *StoreConfig) applyDefaults() {
	s.Namespace = cmp.Or(s.Namespace, s.SchemaName)
	s.ContentField = cmp.Or(s.ContentField, DefaultContentField)
	s.EmbeddingField = cmp.Or(s.EmbeddingField, DefaultEmbeddingField)
	s.QueryTensorName = cmp.Or(s.QueryTensorName, DefaultQueryTensorName)
}

// DocumentNamespace returns the namespace of the document IDs in Vespa. It is
// derived from Namespace, Space, and Dimensions.
func (s StoreConfig) DocumentNamespace() string {
	s.applyDefaults()
	return s.Namespace + "_" + s.Space.StorageKey() + "_" + strconv.Itoa(s.Dimensions)
}
