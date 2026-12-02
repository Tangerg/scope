package milvus

import (
	"errors"
	"fmt"

	"github.com/milvus-io/milvus/client/v3/column"
	"github.com/milvus-io/milvus/client/v3/entity"
	"github.com/milvus-io/milvus/client/v3/milvusclient"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

type nativeRecord struct {
	doc      *document.Document
	metadata string
}

type rankedDocument struct {
	result *vectorstore.SearchResult
	raw    float64
}

func encodeDocumentMetadata(doc *document.Document, policy nativePolicy) (string, error) {
	if doc.Media != nil {
		return "", vectorstore.ErrInvalidDocument
	}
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

func decodeRows(rows milvusclient.ResultSet, policy nativePolicy) ([]nativeRecord, error) {
	columns, err := documentColumns(rows)
	if err != nil || columns == nil {
		return nil, err
	}
	records := make([]nativeRecord, rows.Len())
	for position := range rows.Len() {
		if records[position], err = columns.record(position, policy); err != nil {
			return nil, err
		}
	}
	return records, nil
}

// nativeColumns holds the document columns of one result set by name.
type nativeColumns map[string]column.Column

// documentColumns returns nil for a result without rows.
func documentColumns(rows milvusclient.ResultSet) (nativeColumns, error) {
	if rows.Err != nil || rows.Len() == 0 {
		return nil, rows.Err
	}
	columns := make(nativeColumns, len(rows.Fields))
	for _, value := range rows.Fields {
		columns[value.Name()] = value
	}
	for _, name := range documentFields {
		if columns[name] == nil {
			return nil, fmt.Errorf("milvus: missing native column %s", name)
		}
	}
	return columns, nil
}

func (n nativeColumns) record(position int, policy nativePolicy) (nativeRecord, error) {
	id, err := n.varChar(fieldID, position)
	if err != nil {
		return nativeRecord{}, err
	}
	content, err := n.varChar(fieldContent, position)
	if err != nil {
		return nativeRecord{}, err
	}
	facts, err := n.varChar(fieldMeta, position)
	if err != nil {
		return nativeRecord{}, err
	}
	doc := new(document.Document)
	if err = doc.UnmarshalStoredMetadata([]byte(facts)); err != nil {
		return nativeRecord{}, err
	}
	doc.ID, doc.Text = id, content
	if err = vectorstore.ValidateDocument(doc); err != nil {
		return nativeRecord{}, err
	}
	raw, err := n[fieldVector].Get(position)
	if err != nil {
		return nativeRecord{}, err
	}
	vector, ok := raw.(entity.FloatVector)
	if !ok {
		return nativeRecord{}, errors.New("milvus: native vector is not FLOAT_VECTOR")
	}
	if err := policy.validateVector(vector); err != nil {
		return nativeRecord{}, err
	}
	return nativeRecord{doc: doc, metadata: facts}, nil
}

func (n nativeColumns) varChar(name string, position int) (string, error) {
	raw, err := n[name].Get(position)
	if err != nil {
		return "", err
	}
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("milvus: column %s is not a non-null VARCHAR", name)
	}
	return value, nil
}
