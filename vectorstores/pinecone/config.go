package pinecone

import (
	"context"
	"errors"
	"strings"

	pineconesdk "github.com/pinecone-io/go-pinecone/v8/pinecone"
	"github.com/samber/lo"
	"google.golang.org/grpc"

	"github.com/Tangerg/scope/core/vectorstore"
)

const (
	Provider            = "pinecone"
	vectorField         = "_values"
	MaxTopK             = 10000
	contentField        = "content"
	metadataField       = "metadata_json"
	maximumIDsPerDelete = 1000

	termsField = "metadata_terms"
	// SpaceTag is the tag of the index that holds its [vectorstore.SpaceID].
	SpaceTag = "scope_vector_space"
)

// APIClient is implemented by the client of the Pinecone SDK.
type APIClient interface {
	DescribeIndex(context.Context, string) (*pineconesdk.Index, error)
	Index(pineconesdk.NewIndexConnParams, ...grpc.DialOption) (*pineconesdk.IndexConnection, error)
}

type StoreConfig struct {
	Client    APIClient
	IndexName string
	Namespace string
	Space     vectorstore.SpaceID
}

func (s StoreConfig) Validate() error {
	if lo.IsNil(s.Client) {
		return ErrMissingClient
	}
	if s.IndexName == "" || strings.TrimSpace(s.IndexName) != s.IndexName {
		return ErrMissingIndexName
	}
	if err := validateNativeIdentifier(s.Namespace, true); err != nil {
		return err
	}
	return s.Space.Validate()
}

var (
	ErrMissingClient    = errors.New("pinecone: Client is required")
	ErrMissingIndexName = errors.New("pinecone: IndexName is required")

	ErrIncompatibleIndex = errors.New("pinecone: native index is incompatible")
)
