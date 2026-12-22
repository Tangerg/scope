package azurecosmos

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"

	"github.com/Tangerg/scope/core/document"
)

const (
	maxItemBytes         = 2 * 1024 * 1024
	nativeMaximumIDBytes = 1023
)

type itemRecord struct {
	ID           string    `json:"id"`
	PartitionKey string    `json:"partition_key"`
	Content      string    `json:"content"`
	Metadata     string    `json:"metadata"`
	Embedding    []float32 `json:"embedding"`
}

func (i itemRecord) marshal() ([]byte, error) {
	body, err := jsonv2.Marshal(i)
	if err != nil {
		return nil, err
	}
	if len(body) > maxItemBytes {
		return nil, errors.New("azurecosmos: item exceeds the native 2 MiB budget")
	}
	return body, nil
}

func validateID(id string) error {
	if !utf8.ValidString(id) || id == "" || len(id) > nativeMaximumIDBytes || strings.ContainsAny(id, "/\\?#") {
		return errors.New("azurecosmos: item ID is invalid for the native SDK")
	}
	return nil
}

func encodeDocument(doc *document.Document, partition string) (itemRecord, error) {
	if err := validateID(doc.ID); err != nil {
		return itemRecord{}, err
	}
	encoded, err := doc.MarshalStoredMetadata()
	if err != nil {
		return itemRecord{}, err
	}
	record := itemRecord{ID: doc.ID, PartitionKey: partition, Content: doc.Text, Metadata: string(encoded)}
	if _, err = record.marshal(); err != nil {
		return itemRecord{}, err
	}
	return record, nil
}

// projectedItem holds the fields the store's statements project. A statement
// that does not select a field leaves it empty.
type projectedItem struct {
	ID       string      `json:"id"`
	Content  string      `json:"content"`
	Metadata string      `json:"metadata"`
	ETag     azcore.ETag `json:"_etag"`
	Score    *float64    `json:"score"`
}

func (p projectedItem) document() (*document.Document, error) {
	doc := &document.Document{ID: p.ID, Text: p.Content}
	if err := doc.UnmarshalStoredMetadata([]byte(p.Metadata)); err != nil {
		return nil, fmt.Errorf("azurecosmos: decode metadata of item %q: %w", p.ID, err)
	}
	return doc, nil
}
