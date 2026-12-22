package milvus

import (
	"errors"
	"fmt"

	"github.com/milvus-io/milvus/client/v3/column"
	"github.com/milvus-io/milvus/client/v3/milvusclient"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

// storedRecord is one row as read; a scan leaves content empty.
type storedRecord struct{ id, metadata, content string }

func (s storedRecord) document() (*document.Document, error) {
	doc := &document.Document{ID: s.id, Text: s.content}
	if err := doc.UnmarshalStoredMetadata([]byte(s.metadata)); err != nil {
		return nil, fmt.Errorf("milvus: decode metadata of %q: %w", s.id, err)
	}
	return doc, nil
}

func encodeDocumentMetadata(doc *document.Document, policy nativePolicy) (string, error) {
	if len(doc.ID) > policy.idBytes {
		return "", ErrDocumentIDTooLong
	}
	if len(doc.Text) > policy.contentBytes {
		return "", ErrDocumentContentTooLong
	}
	facts, err := doc.MarshalStoredMetadata()
	if err != nil {
		return "", err
	}
	if len(facts) > policy.metadataBytes {
		return "", errors.New("milvus: metadata exceeds the native VARCHAR capacity")
	}
	return string(facts), nil
}

func encodeColumns(records []vectorstore.Record, policy nativePolicy) ([]column.Column, []string, error) {
	ids, content, facts := make([]string, len(records)), make([]string, len(records)), make([]string, len(records))
	dense := make([][]float32, len(records))
	for position, record := range records {
		metadata, err := encodeDocumentMetadata(record.Document, policy)
		if err != nil {
			return nil, nil, err
		}
		vector, err := policy.vector(record.Values)
		if err != nil {
			return nil, nil, err
		}
		ids[position] = record.Document.ID
		content[position] = record.Document.Text
		facts[position] = metadata
		dense[position] = vector
	}
	return []column.Column{
		column.NewColumnVarChar(fieldID, ids), column.NewColumnVarChar(fieldContent, content),
		column.NewColumnVarChar(fieldMeta, facts), column.NewColumnFloatVector(fieldVector, policy.dimensions, dense),
	}, ids, nil
}

// decodeRows reads the named VARCHAR columns of one native result.
func decodeRows(rows milvusclient.ResultSet, names []string) ([]storedRecord, error) {
	if rows.Err != nil || rows.Len() == 0 {
		return nil, rows.Err
	}
	columns := make(map[string]column.Column, len(rows.Fields))
	for _, value := range rows.Fields {
		columns[value.Name()] = value
	}
	records := make([]storedRecord, rows.Len())
	for _, name := range names {
		values, ok := columns[name].(*column.ColumnVarChar)
		if !ok || values.Len() != len(records) {
			return nil, fmt.Errorf("milvus: result has no complete VARCHAR column %s", name)
		}
		for position, value := range values.Data() {
			switch name {
			case fieldID:
				records[position].id = value
			case fieldMeta:
				records[position].metadata = value
			case fieldContent:
				records[position].content = value
			}
		}
	}
	return records, nil
}
