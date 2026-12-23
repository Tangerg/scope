package document

import (
	"fmt"

	"github.com/Tangerg/scope/core/metadata"
)

// StoredProvenanceKey is the member of a stored metadata cell that holds the
// provenance. Document metadata cannot use it.
const StoredProvenanceKey = "_scope_document_provenance"

type storedOrigin struct {
	Provenance   *Provenance `json:"provenance"`
	NullMetadata bool        `json:"null_metadata,omitzero"`
}

func ValidateStoredMetadata(facts metadata.Map) error {
	if facts.Has(StoredProvenanceKey) {
		return fmt.Errorf("%w: reserved physical metadata key %q", ErrInvalidDocument, StoredProvenanceKey)
	}
	return nil
}
