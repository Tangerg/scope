package inmemory

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

type checkedCancellation struct {
	context.Context
	checked chan struct{}
	once    sync.Once
}

func (c *checkedCancellation) Err() error {
	err := c.Context.Err()
	c.once.Do(func() { close(c.checked) })
	return err
}

func TestDeleteIDsCanceledWhileWaitingForMutationLock(t *testing.T) {
	const space vectorstore.SpaceID = "unit-v1"
	store, err := NewStore(t.Context(), StoreConfig{Space: space, Dimensions: 1})
	if err != nil {
		t.Fatal(err)
	}
	batch := &vectorstore.Batch{Space: space, Records: []vectorstore.Record{
		{Document: &document.Document{ID: "one", Text: "one"}, Values: []float64{1}},
	}}
	if err := store.Upsert(t.Context(), batch); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	checked := &checkedCancellation{Context: ctx, checked: make(chan struct{})}
	deleted := make(chan error, 1)
	store.mu.Lock()
	go func() { deleted <- store.DeleteIDs(checked, []string{"one"}) }()
	<-checked.checked
	cancel()
	store.mu.Unlock()
	if err := <-deleted; !errors.Is(err, context.Canceled) || store.Len() != 1 {
		t.Fatalf("canceled delete = %v, remaining records = %d", err, store.Len())
	}
}
