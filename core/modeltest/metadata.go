package modeltest

import (
	"testing"

	"github.com/Tangerg/scope/core/metadata"
)

// Metadata reports a malformed fixture at its declaration, before it can be
// mistaken for a domain or wire error from the operation under test.
func Metadata[V any](t testing.TB, values map[string]V) metadata.Map {
	t.Helper()
	fields, err := metadata.FromValues(values)
	if err != nil {
		t.Fatalf("invalid metadata fixture: %v", err)
	}
	return fields
}
