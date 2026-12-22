package s3vectors

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

func TestStoredIdentityMustSatisfyCoreIndexContract(t *testing.T) {
	store := newProtocolFixture(t, &document.Document{ID: " ", Text: "text"}).store()
	if docs, err := store.Scan(t.Context(), vectorstore.ScanRequest{Budget: scanBudget()}); docs != nil || !errors.Is(err, vectorstore.ErrMissingDocumentID) {
		t.Fatalf("scan = %v, %v; want Core missing ID error", docs, err)
	}
	response, err := store.Query(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query")})
	if response != nil || !errors.Is(err, vectorstore.ErrMissingDocumentID) {
		t.Fatalf("query = %v, %v; want Core missing ID error", response, err)
	}
}
