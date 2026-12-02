package azureaisearch

import (
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func TestSpaceFilterAndScanBudget(t *testing.T) {
	f := newProtocolFixture(t)
	s := f.store()
	f.put(&document.Document{ID: "a", Text: "a"}, &document.Document{ID: "b", Text: "b"})
	for _, test := range []struct {
		space   vectorstore.SpaceID
		options vectorstore.SearchOptions
		want    error
	}{
		{"other", vectorstore.SearchOptions{}, vectorstore.ErrIncompatibleSpace},
		{testSpace, vectorstore.SearchOptions{Filter: filter.EQ("nonmatch", 1)}, vectorstore.ErrUnsupportedFilter},
		{testSpace, vectorstore.SearchOptions{TopK: maximumResultsPerPage + 1}, vectorstore.ErrInvalidOptions},
	} {
		if err := s.CheckQuery(t.Context(), test.space, test.options); !errors.Is(err, test.want) {
			t.Fatalf("query preflight = %v, want %v", err, test.want)
		}
		q := &vectorstore.Query{Space: test.space, Values: []float64{1, 0}, Options: test.options}
		if found, err := s.Query(t.Context(), q); found != nil || !errors.Is(err, test.want) {
			t.Fatalf("query=%v, err=%v", found, err)
		}
	}
	if len(f.bodies) != 0 {
		t.Fatal("a rejected query read data")
	}
	for _, records := range []bool{false, true} {
		request := testScanRequest(filter.EQ("missing", 42))
		if records {
			request.Budget.MaxRecords = 1
		} else {
			request.Budget.MaxBytes = 1
		}
		if out, err := s.Scan(t.Context(), request); out != nil || !errors.Is(err, vectorstore.ErrScanBudget) {
			t.Fatalf("scan=%v, err=%v", out, err)
		}
	}
	c := f.config()
	c.Space = "other"
	if _, err := NewStore(t.Context(), c); !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Fatalf("different space bound same native field: %v", err)
	}
}

func TestPerKeyWriteEvidence(t *testing.T) {
	f := newProtocolFixture(t)
	s := f.store()
	f.write = func(w http.ResponseWriter, _ []metadata.Map) {
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`{"value":[{"key":"unknown","status":true,"statusCode":500},{"key":"ok","status":true,"statusCode":201},{"key":"rejected","status":false,"statusCode":400}]}`))
	}
	docs := []*document.Document{{ID: "ok", Text: "a"}, {ID: "rejected", Text: "b"}, {ID: "unknown", Text: "c"}}
	var write *vectorstore.WriteError
	if err := s.Upsert(t.Context(), testBatch(docs)); !errors.As(err, &write) || !slices.Equal(write.Outcome().Acknowledged, []string{"ok"}) || !slices.Equal(write.Outcome().Rejected, []string{"rejected"}) || !slices.Equal(write.Outcome().Unconfirmed, []string{"unknown"}) || len(write.Outcome().Unattempted) != 0 {
		t.Fatalf("write evidence: %#v", write)
	}
}

func TestMalformedWriteAcknowledgmentRetainsOriginalIdentities(t *testing.T) {
	f := newProtocolFixture(t)
	store := f.store()
	f.write = func(w http.ResponseWriter, _ []metadata.Map) {
		_, _ = w.Write([]byte(`{"value":[{"key":"one","status":false,"statusCode":400},{"key":"two","status":true,"statusCode":201},{"key":"other","status":true,"statusCode":201}]}`))
	}
	docs := []*document.Document{{ID: "one", Text: "first"}, {ID: "two", Text: "second"}, {ID: "three", Text: "third"}}
	err := store.Upsert(t.Context(), testBatch(docs))
	var write *vectorstore.WriteError
	if !errors.As(err, &write) {
		t.Fatalf("malformed acknowledgment lost write evidence: %v", err)
	}
	outcome := write.Outcome()
	if !slices.Equal(outcome.Unconfirmed, []string{"one", "two", "three"}) || len(outcome.Acknowledged) != 0 || len(outcome.Rejected) != 0 || len(outcome.Unattempted) != 0 {
		t.Fatalf("malformed acknowledgment rewrote attempted identities: %+v", outcome)
	}
}
