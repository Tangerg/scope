package inmemory_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/inmemory"
)

func TestStoreSnapshotsIndexedAndReturnedDocuments(t *testing.T) {
	s := newStore(t)
	d := &document.Document{ID: "one", Text: "original"}
	if err := s.Upsert(t.Context(), batch([]*document.Document{d})); err != nil {
		t.Fatal(err)
	}
	d.Text = "changed by caller"
	q := &vectorstore.Query{Space: testSpace, Values: vectorFor("original")}
	r, err := s.Query(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if r.Results[0].Document.Text != "original" {
		t.Fatalf("stored text changed without Index: %q", r.Results[0].Document.Text)
	}
	r.Results[0].Document.Text = "changed through search result"
	next, err := s.Query(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if next.Results[0].Document.Text != "original" {
		t.Fatalf("stored text changed through result: %q", next.Results[0].Document.Text)
	}
}

func TestStableTies(t *testing.T) {
	s := newStore(t)
	ds := make([]*document.Document, 16)
	for i := range ds {
		ds[i] = &document.Document{ID: fmt.Sprintf("doc-%02d", i), Text: "same"}
	}
	if err := s.Upsert(t.Context(), batch(ds)); err != nil {
		t.Fatal(err)
	}
	q := &vectorstore.Query{Space: testSpace, Values: vectorFor("same"), Options: vectorstore.SearchOptions{TopK: 5}}
	for range 20 {
		r, err := s.Query(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.ValidateFor(q.Options); err != nil {
			t.Fatal(err)
		}
		if len(r.Results) != q.Options.TopK {
			t.Fatalf("returned %d results, want %d", len(r.Results), q.Options.TopK)
		}
		for rank, hit := range r.Results {
			if want := fmt.Sprintf("doc-%02d", rank); hit.Document.ID != want {
				t.Fatalf("rank %d ID=%q, want %q", rank, hit.Document.ID, want)
			}
		}
	}
}

func TestQueryScoresSnapshotWhileIndexIsUpdated(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	wait := sync.OnceFunc(func() { close(entered); <-release })
	store, createErr := inmemory.NewStore(t.Context(), inmemory.StoreConfig{
		Space: testSpace, Dimensions: 4,
		Similarity: func(_, _ []float64) vectorstore.Score { wait(); return 1 },
	})
	if createErr != nil {
		t.Fatal(createErr)
	}
	upsert := func(text string) error {
		return store.Upsert(t.Context(), batch([]*document.Document{{ID: "one", Text: text}}))
	}
	if err := upsert("original"); err != nil {
		t.Fatal(err)
	}
	queried := make(chan string, 1)
	go func() {
		response, err := store.Query(t.Context(), queryFor("original"))
		if err != nil || len(response.Results) != 1 {
			t.Errorf("concurrent query = %v, %v", response, err)
			queried <- ""
			return
		}
		queried <- response.Results[0].Document.Text
	}()
	<-entered
	updated := make(chan error, 1)
	go func() { updated <- upsert("replacement") }()
	select {
	case err := <-updated:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		close(release)
		<-updated
		<-queried
		t.Fatal("upsert blocked behind the similarity callback")
	}
	close(release)
	if got := <-queried; got != "original" {
		t.Fatalf("active query returned %q", got)
	}
	response, err := store.Query(t.Context(), queryFor("replacement"))
	if err != nil || len(response.Results) != 1 || response.Results[0].Document.Text != "replacement" {
		t.Fatalf("following query = %v, %v", response, err)
	}
}

func TestConcurrentQueriesKeepTheirOwnIndexThroughDeletion(t *testing.T) {
	var pause func()
	store, err := inmemory.NewStore(t.Context(), inmemory.StoreConfig{
		Space: testSpace, Dimensions: 4,
		Similarity: func(_, _ []float64) vectorstore.Score {
			if wait := pause; wait != nil {
				pause = nil
				wait()
			}
			return 1
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Each query stops at its first score. Start the next query only once the
	// previous one is paused, then let the older snapshot finish first.
	start := func(text string) func() {
		t.Helper()
		indexDocuments(t, store, mustDoc(t, "a", text, nil), mustDoc(t, "b", text, nil), mustDoc(t, "c", text, nil))
		entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		pause = func() { close(entered); <-release }
		go func() {
			defer close(done)
			got, err := search(store, t.Context(), queryFor(text))
			if err != nil || len(got) != 3 {
				t.Errorf("query %q returned %d results, %v", text, len(got), err)
				return
			}
			for _, hit := range got {
				if hit.Document.Text != text {
					t.Errorf("query %q saw %q", text, hit.Document.Text)
				}
			}
		}()
		select {
		case <-entered:
		case <-done:
			t.Fatal("query finished without scoring")
		}
		return func() { close(release); <-done }
	}
	checkEmpty := func() {
		t.Helper()
		got, err := search(store, t.Context(), queryFor("after mutation"))
		if err != nil || len(got) != 0 || store.Len() != 0 {
			t.Fatalf("subsequent query = %v, %v, size %d", got, err, store.Len())
		}
	}
	first := start("first")
	second := start("second")
	first()
	if err := store.DeleteIDs(t.Context(), []string{"a", "b", "c"}); err != nil {
		t.Error(err)
	}
	second()
	checkEmpty()
	third := start("third")
	store.Clear()
	third()
	checkEmpty()
}
