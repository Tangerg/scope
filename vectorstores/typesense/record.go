package typesense

import (
	"encoding/base64"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/document"
)

type storedRecord struct {
	ID        string    `json:"id"`
	Content   string    `json:"content"`
	Metadata  string    `json:"metadata"`
	Embedding []float32 `json:"embedding"`
}

func (s storedRecord) document() (*document.Document, error) {
	id, err := decodeKey(s.ID)
	if err != nil {
		return nil, err
	}
	doc := &document.Document{ID: id, Text: s.Content}
	if err = doc.UnmarshalStoredMetadata([]byte(s.Metadata)); err != nil {
		return nil, fmt.Errorf("typesense: decode metadata of %q: %w", id, err)
	}
	return doc, nil
}

func encodeKey(id string) (string, error) {
	if id == "" || !utf8.ValidString(id) {
		return "", errors.New("typesense: Core document ID must be nonempty valid UTF-8")
	}
	return base64.RawURLEncoding.EncodeToString([]byte(id)), nil
}

func decodeKey(key string) (string, error) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(key)
	if err != nil || len(raw) == 0 || !utf8.Valid(raw) || base64.RawURLEncoding.EncodeToString(raw) != key {
		return "", errors.New("typesense: native key is not the canonical Core ID encoding")
	}
	return string(raw), nil
}

func encodeDocument(doc *document.Document) (storedRecord, error) {
	key, err := encodeKey(doc.ID)
	if err != nil {
		return storedRecord{}, err
	}
	encoded, err := doc.MarshalStoredMetadata()
	if err != nil {
		return storedRecord{}, err
	}
	return storedRecord{ID: key, Content: doc.Text, Metadata: string(encoded)}, nil
}
