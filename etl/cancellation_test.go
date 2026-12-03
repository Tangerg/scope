package etl_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/etl"
)

func TestDocumentStagesHonorCancellationWithoutDocuments(t *testing.T) {
	splitterPolicy, err := etl.NewSeparatorSplitter(etl.SeparatorSplitterConfig{})
	if err != nil {
		t.Fatal(err)
	}
	splitter := documentSplitter(t, splitterPolicy)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, docs := range [][]*document.Document{nil, {}} {
		if _, err := splitter.Split(ctx, docs); !errors.Is(err, context.Canceled) {
			t.Errorf("Split error = %v, want context.Canceled", err)
		}
	}
}
