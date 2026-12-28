package qdrant

import (
	"context"
	"errors"
	"strings"

	sdkqdrant "github.com/qdrant/go-client/qdrant"
	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/vectorstore"
)

const (
	Provider      = "qdrant"
	contentField  = "content"
	metadataField = "metadata_json"
	termsField    = "metadata_terms"
	// SpaceMetadataKey is the key of the collection metadata that holds the
	// [vectorstore.SpaceID].
	SpaceMetadataKey = "scope.vector_space"
)

// APIClient is implemented by the client of the Qdrant SDK.
type APIClient interface {
	ListCollections(context.Context) ([]string, error)
	GetCollectionInfo(context.Context, string) (*sdkqdrant.CollectionInfo, error)
	Upsert(context.Context, *sdkqdrant.UpsertPoints) (*sdkqdrant.UpdateResult, error)
	Query(context.Context, *sdkqdrant.QueryPoints) ([]*sdkqdrant.ScoredPoint, error)
	Delete(context.Context, *sdkqdrant.DeletePoints) (*sdkqdrant.UpdateResult, error)
}

type StoreConfig struct {
	Client         APIClient
	CollectionName string
	Space          vectorstore.SpaceID
}

func (s StoreConfig) Validate() error {
	if lo.IsNil(s.Client) {
		return ErrMissingClient
	}
	if s.CollectionName == "" || strings.TrimSpace(s.CollectionName) != s.CollectionName {
		return ErrMissingCollectionName
	}
	return s.Space.Validate()
}

var (
	ErrMissingClient         = errors.New("qdrant: Client is required")
	ErrMissingCollectionName = errors.New("qdrant: CollectionName is required")

	ErrInvalidPointID         = errors.New("qdrant: invalid point ID")
	ErrIncompatibleCollection = errors.New("qdrant: incompatible native collection")
)
