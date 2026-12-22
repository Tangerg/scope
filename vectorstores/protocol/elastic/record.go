package elastic

import (
	"cmp"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/core/document"
	corevector "github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
)

// Record fields of the strict three-field mapping. A record's _source holds
// exactly these members, and its native _id is its sole identity.
const (
	ContentField   = "content"
	EmbeddingField = "embedding"
	MetadataField  = "metadata_json"
)

const (
	dynamicMappingStrict = "strict"
	sourceModeStored     = "stored"
	fieldTypeText        = "text"
	fieldTypeKeyword     = "keyword"
)

var (
	ErrIndexMissing      = errors.New("elastic: index not found")
	ErrIncompatibleIndex = errors.New("elastic: native index is incompatible")
)

// StoredDocument is the exact _source of one record. Metadata is one Core JSON
// string rather than native mapped terms, so every Core value keeps its meaning.
type StoredDocument struct {
	Content      string                          `json:"content"`
	Embedding    corevector.Coordinates[float32] `json:"embedding"`
	MetadataJSON string                          `json:"metadata_json"`
}

func decodeRecord(hit Hit, schema Schema) (*document.Document, error) {
	if err := hit.Validate(); err != nil {
		return nil, err
	}
	var record StoredDocument
	if err := jsonv2.Unmarshal(hit.Source, &record, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, err
	}
	if err := vectorstore.RequireWidth(record.Embedding, schema.Dimensions()); err != nil {
		return nil, err
	}
	if err := schema.ValidateIndexedVector(record.Embedding); err != nil {
		return nil, err
	}
	doc := new(document.Document)
	if err := doc.UnmarshalStoredMetadata([]byte(record.MetadataJSON)); err != nil {
		return nil, err
	}
	doc.ID, doc.Text = hit.ID, record.Content
	if err := vectorstore.ValidateDocument(doc); err != nil {
		return nil, err
	}
	return doc, nil
}

// indexMapping is the engine-neutral part of an index mapping: the namespace
// declaration and the strict record layout both engines require. Each engine
// admits its own embedding field.
type indexMapping struct {
	Meta struct {
		Space string `json:"scope_vector_space"`
	} `json:"_meta"`
	Dynamic    string                    `json:"dynamic"`
	Properties map[string]jsontext.Value `json:"properties"`
	Source     sourceMapping             `json:"_source"`
	Routing    struct {
		Required bool `json:"required"`
	} `json:"_routing"`
	Runtime          map[string]any `json:"runtime"`
	Derived          map[string]any `json:"derived"`
	DynamicTemplates []any          `json:"dynamic_templates"`
}

type mappedField struct {
	Type      string `json:"type"`
	Index     *bool  `json:"index"`
	DocValues *bool  `json:"doc_values"`
}

type sourceMapping struct {
	Enabled  *bool    `json:"enabled"`
	Mode     string   `json:"mode"`
	Includes []string `json:"includes"`
	Excludes []string `json:"excludes"`
}

// complete reports a _source that stores every record field unchanged, which
// reading a record back requires.
func (s sourceMapping) complete() bool {
	disabled := s.Enabled != nil && !*s.Enabled
	return !disabled && len(s.Includes) == 0 && len(s.Excludes) == 0 && (s.Mode == "" || s.Mode == sourceModeStored)
}

// recordFields are the only properties a record index maps.
var recordFields = [...]string{ContentField, MetadataField, EmbeddingField}

func (i indexMapping) admitRecordLayout() error {
	if i.Dynamic != dynamicMappingStrict || len(i.Properties) != len(recordFields) || i.Routing.Required || len(i.Runtime) > 0 || len(i.Derived) > 0 || len(i.DynamicTemplates) > 0 {
		return fmt.Errorf("%w: requires exactly the strict properties without routing or dynamic rules", ErrIncompatibleIndex)
	}
	if !i.Source.complete() {
		return fmt.Errorf("%w: requires complete stored _source", ErrIncompatibleIndex)
	}
	content, err := i.field(ContentField)
	if err != nil || content.Type != fieldTypeText {
		return fmt.Errorf("%w: content must be TEXT", ErrIncompatibleIndex)
	}
	metadata, err := i.field(MetadataField)
	if err != nil || !metadata.storedOnly(fieldTypeKeyword) {
		return fmt.Errorf("%w: metadata_json must be an unindexed KEYWORD without doc values", ErrIncompatibleIndex)
	}
	if _, exists := i.Properties[EmbeddingField]; !exists {
		return fmt.Errorf("%w: requires an embedding field", ErrIncompatibleIndex)
	}
	return nil
}

// storedOnly reports a field of fieldType that is explicitly neither indexed
// nor kept in doc values, so only _source carries it.
func (m mappedField) storedOnly(fieldType string) bool {
	return m.Type == fieldType && m.Index != nil && !*m.Index && m.DocValues != nil && !*m.DocValues
}

func (i indexMapping) field(name string) (mappedField, error) {
	var field mappedField
	raw, exists := i.Properties[name]
	if !exists {
		return field, fmt.Errorf("%w: missing %s", ErrIncompatibleIndex, name)
	}
	return field, jsonv2.Unmarshal(raw, &field)
}

// IndexSettings holds flat explicit settings and the defaults they override.
type IndexSettings struct {
	Settings map[string]string `json:"settings"`
	Defaults map[string]string `json:"defaults"`
}

func (i IndexSettings) Value(name string) string { return cmp.Or(i.Settings[name], i.Defaults[name]) }

// admitIngestPath refuses an ingest pipeline, which could rewrite a record
// between the request and its stored _source.
func (i IndexSettings) admitIngestPath() error {
	for _, name := range []string{defaultPipelineSetting, finalPipelineSetting} {
		if value := i.Value(name); value != PipelineNone {
			return fmt.Errorf("%w: ingest pipeline %q can change document facts", ErrIncompatibleIndex, value)
		}
	}
	return nil
}

func settingNames(names []string) string {
	return strings.Join(append([]string{maxResultWindowSetting, defaultPipelineSetting, finalPipelineSetting}, names...), ",")
}
