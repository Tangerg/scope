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

type IDGenerator interface {
	// Generate returns a non-blank ID in valid UTF-8 without surrounding white
	// space.
	Generate(document *document.Document) (string, error)
}

// SHA256IDGenerator derives the ID of a document from a salt and all fields but
// its current ID. The order of members in a JSON object does not matter, but
// the spelling of a number does.
type SHA256IDGenerator struct {
	salt []byte
}

// NewSHA256IDGenerator copies salt.
func NewSHA256IDGenerator(salt []byte) SHA256IDGenerator {
	return SHA256IDGenerator{salt: bytes.Clone(salt)}
}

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

// UUIDGenerator creates random IDs.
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
