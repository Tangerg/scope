package vectorstore

import (
	"context"

	"github.com/Tangerg/scope/core/vectorstore/filter"
)

type FilterDeleter interface {
	// DeleteWhere removes every document that matches predicate. A zero
	// predicate fails with [filter.ErrMissingPredicate].
	DeleteWhere(ctx context.Context, predicate filter.Predicate) error
}

type IDDeleter interface {
	// DeleteIDs removes the documents with these IDs. Before any native call it
	// rejects an ID that [ValidateDocumentID] rejects. An unknown ID is
	// ignored, a repeated one acts once, and an empty slice does nothing.
	DeleteIDs(ctx context.Context, ids []string) error
}
