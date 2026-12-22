package s3vectors

import (
	"errors"
	"fmt"
	"unicode/utf8"

	s3vdoc "github.com/aws/aws-sdk-go-v2/service/s3vectors/document"
	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
)

const (
	contentMetaKey   = "scope_content"
	metadataMetaKey  = "scope_metadata"
	maxMetadataBytes = 40 * 1024
)

func validateKey(id string) error {
	if !utf8.ValidString(id) || utf8.RuneCountInString(id) < 1 || utf8.RuneCountInString(id) > 1024 {
		return errors.New("s3vectors: key must contain 1 to 1024 valid UTF-8 characters")
	}
	return nil
}

func encodeDocument(doc *document.Document) (s3vdoc.Interface, error) {
	if err := validateKey(doc.ID); err != nil {
		return nil, err
	}
	encoded, err := doc.MarshalStoredMetadata()
	if err != nil {
		return nil, err
	}
	wire := s3vdoc.NewLazyDocument(map[string]string{contentMetaKey: doc.Text, metadataMetaKey: string(encoded)})
	full, err := wire.MarshalSmithyDocument()
	if err != nil {
		return nil, err
	}
	if len(full) > maxMetadataBytes {
		return nil, errors.New("s3vectors: document exceeds the native metadata budget")
	}
	return wire, nil
}

// storedRecord is one native vector's key and metadata, the whole document.
type storedRecord struct {
	key      string
	Content  *string `document:"scope_content"`
	Metadata *string `document:"scope_metadata"`
}

func readRecord(key *string, metadata s3vdoc.Interface) (storedRecord, error) {
	if key == nil || lo.IsNil(metadata) {
		return storedRecord{}, errors.New("s3vectors: native vector is missing its key or metadata")
	}
	record := storedRecord{key: *key}
	if err := metadata.UnmarshalSmithyDocument(&record); err != nil {
		return storedRecord{}, fmt.Errorf("s3vectors: decode metadata of %q: %w", *key, err)
	}
	if record.Content == nil || record.Metadata == nil {
		return storedRecord{}, fmt.Errorf("s3vectors: metadata of %q lacks %s or %s", *key, contentMetaKey, metadataMetaKey)
	}
	return record, nil
}

func (s storedRecord) size() int64 {
	return int64(len(s.key) + len(*s.Content) + len(*s.Metadata))
}

func (s storedRecord) document() (*document.Document, error) {
	doc := &document.Document{ID: s.key, Text: *s.Content}
	if err := doc.UnmarshalStoredMetadata([]byte(*s.Metadata)); err != nil {
		return nil, fmt.Errorf("s3vectors: decode Core metadata of %q: %w", s.key, err)
	}
	return doc, nil
}
