package modeltest

import (
	"testing"

	"github.com/Tangerg/scope/core/metadata"
)

// Metadata fails the test when a value cannot be encoded.
func Metadata[V any](t testing.TB, values map[string]V) metadata.Map {
	t.Helper()
	fields, err := metadata.FromValues(values)
	if err != nil {
		t.Fatalf("invalid metadata fixture: %v", err)
	}
	return fields
}
