package postgres_test

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/postgres"
)

func TestDocumentsHoldNoNULText(t *testing.T) {
	store := new(postgres.Store)
	if err := store.CheckDocument(&document.Document{ID: "nul", Text: "before\x00after"}); !errors.Is(err, vectorstore.ErrInvalidDocument) {
		t.Fatalf("CheckDocument = %v", err)
	}
}
