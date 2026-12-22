package vectorstore

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/document"
)

// ValidateDocument checks stored identity and content. No store keeps media:
// index its text and carry a reference to the original in metadata.
func ValidateDocument(doc *document.Document) error {
	err := validateStorage(doc)
	if err == nil {
		err = doc.Validate()
	}
	return storedError(err)
}

// The document codec owns content and UTF-8 validation. Storage also
// requires a document identity and its own metadata namespace.
func validateStorage(doc *document.Document) error {
	if doc == nil {
		return fmt.Errorf("%w: missing document", ErrInvalidDocument)
	}
	if err := requireID(doc.ID); err != nil {
		return err
	}
	if doc.Media != nil {
		return fmt.Errorf("%w: media is not stored", ErrInvalidDocument)
	}
	return document.ValidateStoredMetadata(doc.Metadata)
}

// Storage callers distinguish invalid documents from other record failures
// such as a bad vector or score. Keep the content failure in the chain.
func storedError(err error) error {
	if err != nil && errors.Is(err, document.ErrInvalidDocument) {
		return fmt.Errorf("%w: %w", ErrInvalidDocument, err)
	}
	return err
}

// ValidateDocumentID checks the identity every stored document carries:
// nonblank, valid UTF-8 text. Stores apply their native key rules after it.
func ValidateDocumentID(id string) error {
	if err := requireID(id); err != nil {
		return err
	}
	if !utf8.ValidString(id) {
		return fmt.Errorf("%w: ID is not valid UTF-8", ErrInvalidDocument)
	}
	return nil
}

func requireID(id string) error {
	if strings.TrimSpace(id) == "" {
		return ErrMissingDocumentID
	}
	return nil
}

// DistinctIDs validates every identity before any native call and returns
// the IDs without repeats, in first-occurrence order.
func DistinctIDs(ids []string) ([]string, error) {
	distinct := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for index, id := range ids {
		if err := ValidateDocumentID(id); err != nil {
			return nil, fmt.Errorf("%w: ids[%d]: %w", ErrInvalidRequest, index, err)
		}
		if _, repeated := seen[id]; !repeated {
			seen[id] = struct{}{}
			distinct = append(distinct, id)
		}
	}
	return distinct, nil
}

// ValidateDocuments additionally rejects empty input and duplicate identities.
func ValidateDocuments(docs []*document.Document) error {
	if len(docs) == 0 {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, ErrEmptyDocuments)
	}
	seen := make(documentIDs, len(docs))
	for i, d := range docs {
		if err := ValidateDocument(d); err != nil {
			return fmt.Errorf("%w: documents[%d]: %w", ErrInvalidRequest, i, err)
		}
		if err := seen.add(d, i); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
		}
	}
	return nil
}

type documentIDs map[string]int

func (d documentIDs) add(doc *document.Document, index int) error {
	if doc == nil {
		return fmt.Errorf("%w: missing document at position %d", ErrInvalidDocument, index)
	}
	if first, ok := d[doc.ID]; ok {
		return fmt.Errorf("%w %q at positions %d and %d", ErrDuplicateDocumentID, doc.ID, first, index)
	}
	d[doc.ID] = index
	return nil
}
