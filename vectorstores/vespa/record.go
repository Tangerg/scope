package vespa

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore"
)

// nativeRecord is one document as written.
type nativeRecord struct {
	id, content, metadata string
	vector                []float32
}

// member is what a visit reads of one document: its identity and the metadata
// its predicate and its conditional deletion depend on.
type member struct{ id, metadata string }

func encodeRecord(record vectorstore.Record, width int) (nativeRecord, error) {
	doc := record.Document
	if err := validateText(doc.ID); err != nil {
		return nativeRecord{}, err
	}
	if err := validateText(doc.Text); err != nil {
		return nativeRecord{}, err
	}
	facts, err := doc.MarshalStoredMetadata()
	if err != nil {
		return nativeRecord{}, err
	}
	values, err := vectorstore.Narrow(record.Values, width)
	if err != nil {
		return nativeRecord{}, err
	}
	return nativeRecord{id: doc.ID, content: doc.Text, metadata: escapeMetadataJSON(facts), vector: values}, nil
}

// Valid JSON syntax is ASCII, so every forbidden text character is inside a
// string. Escaping that inner JSON preserves metadata facts while preventing
// Vespa's string field validator from interpreting their raw code points.
func escapeMetadataJSON(raw []byte) string {
	var escaped strings.Builder
	start := 0
	for index, character := range string(raw) {
		if !isForbiddenTextCharacter(character) {
			continue
		}
		escaped.Write(raw[start:index])
		if character <= 0xffff {
			fmt.Fprintf(&escaped, `\u%04x`, character)
		} else {
			high, low := utf16.EncodeRune(character)
			fmt.Fprintf(&escaped, `\u%04x\u%04x`, high, low)
		}
		start = index + utf8.RuneLen(character)
	}
	if start == 0 {
		return string(raw)
	}
	escaped.Write(raw[start:])
	return escaped.String()
}

func decodeDocument(id, content, facts string) (*document.Document, error) {
	doc := &document.Document{ID: id, Text: content}
	if err := doc.UnmarshalStoredMetadata([]byte(facts)); err != nil {
		return nil, fmt.Errorf("vespa: decode metadata of %q: %w", id, err)
	}
	return doc, nil
}

func requiredString(fields metadata.Map, name string) (string, error) {
	value, present, err := fields.Decode[string](name)
	if err != nil {
		return "", fmt.Errorf("vespa: field %q: %w", name, err)
	}
	if !present {
		return "", fmt.Errorf("vespa: field %q is missing", name)
	}
	return value, nil
}

// Vespa's document IDs and string fields use com.yahoo.text.Text.isTextCharacter.
func validateText(value string) error {
	if !utf8.ValidString(value) {
		return errors.New("vespa: text is not UTF-8")
	}
	for _, character := range value {
		if isForbiddenTextCharacter(character) {
			return errors.New("vespa: string contains a non-text character")
		}
	}
	return nil
}

func isForbiddenTextCharacter(character rune) bool {
	return (character < 0x20 && character != '\t' && character != '\n' && character != '\r') || (character >= 0xD800 && character <= 0xDFFF) || (character >= 0xFDD0 && character <= 0xFDDF) || character&0xffff >= 0xfffe
}

func quoteLiteral(value string) (string, error) {
	raw, err := jsonv2.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
