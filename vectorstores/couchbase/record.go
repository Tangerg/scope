package couchbase

import (
	jsonv2 "encoding/json/v2"
	"fmt"

	"github.com/Tangerg/scope/core/document"
	corevector "github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
)

const maximumDocumentBytes = 20 << 20

type storedDocument struct {
	Content   string                          `json:"content"`
	Metadata  string                          `json:"metadata"`
	Embedding corevector.Coordinates[float64] `json:"embedding"`
}

type scannedRow struct {
	ID       string   `json:"id"`
	Metadata string   `json:"metadata"`
	Content  string   `json:"content"`
	Distance *float64 `json:"distance"`
	CAS      uint64   `json:"cas"`
}

func decodeScannedRow(raw []byte) (scannedRow, error) {
	var row scannedRow
	if err := jsonv2.Unmarshal(raw, &row, jsonv2.RejectUnknownMembers(true)); err != nil {
		return scannedRow{}, fmt.Errorf("couchbase: decode scanned row: %w", err)
	}
	return row, nil
}

func (s scannedRow) document() (*document.Document, error) {
	doc := &document.Document{ID: s.ID, Text: s.Content}
	if err := doc.UnmarshalStoredMetadata([]byte(s.Metadata)); err != nil {
		return nil, fmt.Errorf("couchbase: decode metadata of %s: %w", s.ID, err)
	}
	return doc, nil
}

func encodeStoredDocument(doc *document.Document, vector corevector.Coordinates[float64], policy vectorPolicy) ([]byte, error) {
	if err := policy.admit(vector); err != nil {
		return nil, err
	}
	encoded, err := doc.MarshalStoredMetadata()
	if err != nil {
		return nil, err
	}
	payload, err := jsonv2.Marshal(storedDocument{Content: doc.Text, Metadata: string(encoded), Embedding: vector})
	if err != nil {
		return nil, err
	}
	// The limit of Couchbase applies to the uncompressed value.
	if len(payload) > maximumDocumentBytes {
		return nil, fmt.Errorf("couchbase: %w: encoded document requires %d bytes; native value limit is %d", vectorstore.ErrInvalidDocument, len(payload), maximumDocumentBytes)
	}
	return payload, nil
}
