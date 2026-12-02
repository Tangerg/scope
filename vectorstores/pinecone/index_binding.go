package pinecone

import (
	"context"
	"fmt"

	pineconesdk "github.com/pinecone-io/go-pinecone/v7/pinecone"

	"github.com/Tangerg/scope/core/vectorstore"
)

func readIndex(ctx context.Context, control APIClient, name string, space vectorstore.SpaceID) (string, nativeSchema, error) {
	native, err := control.DescribeIndex(ctx, name)
	if err != nil {
		return "", nativeSchema{}, fmt.Errorf("pinecone: describe native index: %w", err)
	}
	if native.Tags == nil || (*native.Tags)[SpaceTag] != string(space) {
		return "", nativeSchema{}, vectorstore.ErrIncompatibleSpace
	}
	var schema nativeSchema
	if err := schema.read(native, name); err != nil {
		return "", nativeSchema{}, err
	}
	return native.Host, schema, nil
}

// admitQuery holds validated options to what one native query can answer and
// translates their filter.
func admitQuery(options vectorstore.SearchOptions) (*pineconesdk.MetadataFilter, error) {
	if err := options.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return nil, err
	}
	if err := options.RequireResultLimit(MaxTopK); err != nil {
		return nil, err
	}
	return nativeFilter(options.Filter)
}
