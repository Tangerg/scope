package mongodb_test

import (
	"strings"
	"testing"

	"github.com/Tangerg/scope/sessionstores/mongodb"
)

func TestNewStoreRequiresCollection(t *testing.T) {
	config := mongodb.StoreConfig{}
	if err := config.Validate(); err == nil {
		t.Fatal("StoreConfig.Validate should reject a nil Collection")
	}
	if _, err := mongodb.NewStore(t.Context(), config); err == nil || !strings.Contains(err.Error(), "collection") {
		t.Fatalf("NewStore() without a collection = %v, want an error that names it", err)
	}
}
