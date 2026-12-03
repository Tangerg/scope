package storetest_test

import (
	"context"
	"testing"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/core/vectorstore/storetest"
)

type validatingCapabilities struct{}

func (validatingCapabilities) Upsert(_ context.Context, b *vectorstore.Batch) error {
	return b.ValidateFor("fixture")
}

func (validatingCapabilities) Query(_ context.Context, q *vectorstore.Query) (*vectorstore.SearchResponse, error) {
	if err := q.ValidateFor("fixture"); err != nil {
		return nil, err
	}
	return &vectorstore.SearchResponse{}, nil
}

func (validatingCapabilities) DeleteIDs(_ context.Context, ids []string) error {
	_, err := vectorstore.DistinctIDs(ids)
	return err
}

func (validatingCapabilities) DeleteWhere(context.Context, filter.Predicate) error {
	return vectorstore.ErrMissingFilter
}

func TestRun(t *testing.T) {
	storetest.Run(t, validatingCapabilities{}, storetest.Capabilities{
		Upserter: true, Querier: true, IDDeleter: true, FilterDeleter: true,
	})
}
