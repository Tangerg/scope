package etl

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"

	"github.com/google/uuid"

	"github.com/Tangerg/scope/core/document"
)

// IDGenerator produces an identifier for a document. Implementations may
// derive identity from content or generate an unconditional random identity;
// either is bounded by the document, so Generate takes no context.
type IDGenerator interface {
	// Generate returns a non-blank UTF-8 identifier without surrounding whitespace
	// for one document without mutating it. Content-addressed implementations must
	// be deterministic, and every implementation rejects a nil document.
	Generate(document *document.Document) (string, error)
}

// SHA256IDGenerator hashes every document field except its assigned ID, so
// assigning the digest preserves the document's identity.
type SHA256IDGenerator struct {
	salt []byte
}

// NewSHA256IDGenerator snapshots salt so identical documents retain stable IDs
// without sharing caller-owned bytes.
func NewSHA256IDGenerator(salt []byte) SHA256IDGenerator {
	return SHA256IDGenerator{salt: bytes.Clone(salt)}
}

// Generate hashes a JSON projection with ordered object members, minimal string
// escaping, and no whitespace. Number spellings are preserved exactly, avoiding
// precision loss through float64 normalization.
func (s SHA256IDGenerator) Generate(doc *document.Document) (string, error) {
	if doc == nil {
		return "", ErrNilDocument
	}
	if err := doc.Validate(); err != nil {
		return "", fmt.Errorf("etl: generate SHA-256 ID: %w", err)
	}

	hasher := sha256.New()
	if len(s.salt) > 0 {
		_, _ = hasher.Write(s.salt)
		_, _ = hasher.Write([]byte{0})
	}
	// The original document has passed admission, including its current ID.
	// Hash its declared fields so adding content never needs a second schema.
	type documentFields document.Document
	projection := documentFields(*doc)
	projection.ID = ""
	encoded, err := jsonv2.Marshal(projection)
	if err != nil {
		return "", fmt.Errorf("etl: encode document identity: %w", err)
	}
	identity := jsontext.Value(encoded)
	if err := identity.Format(jsontext.ReorderRawObjects(true)); err != nil {
		return "", fmt.Errorf("etl: format document identity: %w", err)
	}
	_, _ = hasher.Write(identity)
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// UUIDGenerator creates non-deterministic document identities when stable
// content identity is not required.
type UUIDGenerator struct{}

func (UUIDGenerator) Generate(doc *document.Document) (string, error) {
	if doc == nil {
		return "", ErrNilDocument
	}
	if err := doc.Validate(); err != nil {
		return "", fmt.Errorf("etl: generate UUID: %w", err)
	}
	return uuid.NewString(), nil
}
