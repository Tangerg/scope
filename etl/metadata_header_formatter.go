package etl

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
)

type MetadataHeaderFormatterConfig struct {
	// ExcludedMetadata lists the keys to leave out.
	ExcludedMetadata []string
}

var _ document.Formatter = MetadataHeaderFormatter{}

// MetadataHeaderFormatter writes the metadata of a document, sorted by key,
// before its text:
//
//	key1: value1
//	key2: value2
//
//	<document text>
//
// Without metadata it writes the text alone. A document with media fails with
// [document.ErrUnsupportedMedia].
type MetadataHeaderFormatter struct {
	excludedMetadata map[string]struct{}
}

func NewMetadataHeaderFormatter(config MetadataHeaderFormatterConfig) MetadataHeaderFormatter {
	return MetadataHeaderFormatter{excludedMetadata: lo.SliceToMap(config.ExcludedMetadata, func(key string) (string, struct{}) {
		return key, struct{}{}
	})}
}

func (m MetadataHeaderFormatter) Format(doc *document.Document) (string, error) {
	if doc == nil {
		return "", ErrNilDocument
	}
	if err := doc.Validate(); err != nil {
		return "", fmt.Errorf("etl: format document: %w", err)
	}
	if doc.Media != nil {
		return "", document.ErrUnsupportedMedia
	}
	var header []byte
	for _, key := range slices.Sorted(doc.Metadata.Keys()) {
		if _, excluded := m.excludedMetadata[key]; excluded {
			continue
		}
		header = append(header, key...)
		header = append(header, ':', ' ')
		var err error
		header, err = appendMetadataText(header, jsontext.Value(doc.Metadata.Raw(key)))
		if err != nil {
			return "", fmt.Errorf("etl: format metadata %q: %w", key, err)
		}
		header = append(header, '\n')
	}
	if len(header) == 0 {
		return doc.Text, nil
	}
	return string(header) + "\n" + doc.Text, nil
}

func appendMetadataText(dst []byte, value jsontext.Value) ([]byte, error) {
	switch value.Kind() {
	case jsontext.KindNull:
		return dst, nil
	case jsontext.KindString:
		var text string
		if err := jsonv2.Unmarshal(value, &text); err != nil {
			return nil, err
		}
		return append(dst, text...), nil
	default:
		return jsontext.AppendFormat(dst, value, jsontext.PreserveRawStrings(true))
	}
}
