package metadata

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"iter"
	"maps"
	"reflect"
	"unicode/utf8"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var (
	ErrNilMap       = errors.New("metadata: nil map")
	ErrEmptyKey     = errors.New("metadata: empty key")
	ErrInvalidValue = errors.New("metadata: invalid JSON value")
)

// Map holds validated JSON entries. The zero value encodes as null and
// accepts writes. Use [NewMap] for a present empty object. Assignment shares
// the underlying map. Use [Map.Clone] before making independent changes.
type Map struct {
	// Stored bytes are immutable. Only Set and UnmarshalJSONFrom admit new values.
	fields map[string]json.RawMessage
}

func NewMap() Map { return Map{fields: make(map[string]json.RawMessage)} }

func FromValues[V any](values map[string]V) (Map, error) {
	if values == nil {
		return Map{}, nil
	}
	m := Map{fields: make(map[string]json.RawMessage, len(values))}
	for key, value := range values {
		if err := m.Set(key, value); err != nil {
			return Map{}, err
		}
	}
	return m, nil
}

func (m Map) IsZero() bool           { return m.fields == nil }
func (m Map) Len() int               { return len(m.fields) }
func (m Map) Keys() iter.Seq[string] { return maps.Keys(m.fields) }
func (m Map) Has(key string) bool    { _, ok := m.fields[key]; return ok }

// Raw returns independently owned JSON. A missing key returns nil, distinct
// from a present JSON null.
func (m Map) Raw(key string) json.RawMessage { return bytes.Clone(m.fields[key]) }

// RawValues returns independently owned json.RawMessage values in a JSON
// object. This keeps exact numbers intact across SDKs that treat json.Number
// as strings in open fields.
func (m Map) RawValues() map[string]any {
	if m.IsZero() {
		return nil
	}
	values := make(map[string]any, m.Len())
	for key := range m.fields {
		values[key] = m.Raw(key)
	}
	return values
}

func validateKey(key string) error {
	if key == "" {
		return ErrEmptyKey
	}
	if !utf8.ValidString(key) {
		return fmt.Errorf("metadata: key %q: %w", key, ErrInvalidValue)
	}
	return nil
}

// Set encodes value before publishing it. Raw JSON keeps its string escapes
// and number spellings for consumers that render the original values.
func (m *Map) Set(key string, value any) error {
	if m == nil {
		return ErrNilMap
	}
	if err := validateKey(key); err != nil {
		return err
	}
	encoded, err := jsonv2.Marshal(value, jsonv2.Deterministic(true), jsontext.PreserveRawStrings(true))
	if err != nil {
		return fmt.Errorf("metadata: encode %q: %w: %w", key, ErrInvalidValue, err)
	}
	if m.fields == nil {
		m.fields = make(map[string]json.RawMessage)
	}
	m.fields[key] = encoded
	return nil
}

// SetCoreFields adds the fields Core owns to an open native object. A field the
// object already carries fails with [ErrCoreOwnedField] even when Core leaves
// it unset: whoever set it bypassed the Core option that means the same thing.
func (m *Map) SetCoreFields(fields ...CoreField) error {
	if m == nil {
		return ErrNilMap
	}
	for _, field := range fields {
		if m.Has(field.Name) {
			return fmt.Errorf("%w: %q", ErrCoreOwnedField, field.Name)
		}
	}
	for _, field := range fields {
		if value := reflect.ValueOf(field.Value); !value.IsValid() || value.IsZero() {
			continue
		}
		if err := m.Set(field.Name, field.Value); err != nil {
			return err
		}
	}
	return nil
}

func (m Map) Delete(key string) { delete(m.fields, key) }

// Merge overwrites matching keys without sharing writable state. An empty
// source leaves the receiver unchanged, including its presence.
func (m *Map) Merge(source Map) {
	if source.Len() == 0 {
		return
	}
	if m.fields == nil {
		*m = source.Clone()
		return
	}
	maps.Copy(m.fields, source.fields)
}

var projectionNumbers = jsonv2.WithUnmarshalers(jsoncodec.NumbersAs[json.Number]())

// Decode gives user-defined unmarshalers a detached input buffer. They may
// keep or modify those bytes without changing any published metadata.
// Numbers decoded into any retain their spelling as [json.Number]. T may
// declare only the members it needs; [Extensions.Decode] requires all of them.
func (m Map) Decode[T any](key string) (T, bool, error) {
	var zero T
	if err := validateKey(key); err != nil {
		return zero, false, err
	}
	raw := m.Raw(key)
	if raw == nil {
		return zero, false, nil
	}
	var value T
	if err := jsonv2.Unmarshal(raw, &value, projectionNumbers); err != nil {
		return zero, true, fmt.Errorf("metadata: decode %q: %w", key, err)
	}
	return value, true, nil
}

// Value decodes one JSON tree with json.Number at every depth. Both a
// missing field and JSON null return nil. Use Has to distinguish them.
func (m Map) Value(key string) (any, error) {
	raw, ok := m.fields[key]
	if !ok {
		return nil, nil
	}
	v, err := jsoncodec.Unmarshal[any](raw)
	if err != nil {
		return nil, fmt.Errorf("metadata: decode %q: %w: %w", key, ErrInvalidValue, err)
	}
	return v, nil
}

// Values returns independent JSON trees, preserving exact number spellings.
func (m Map) Values() (map[string]any, error) {
	if m.IsZero() {
		return nil, nil
	}
	values := make(map[string]any, m.Len())
	for key := range m.fields {
		value, err := m.Value(key)
		if err != nil {
			return nil, err
		}
		values[key] = value
	}
	return values, nil
}

func (m Map) Clone() Map { return Map{fields: maps.Clone(m.fields)} }

// Equal compares presence and encoded entries. JSON null and {} are distinct.
func (m Map) Equal(other Map) bool {
	return m.IsZero() == other.IsZero() && maps.EqualFunc(m.fields, other.fields, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) })
}

func (m *Map) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if m.IsZero() {
		return encoder.WriteToken(jsontext.Null)
	}
	return jsoncodec.Encode(encoder, &m.fields)
}

func (m *Map) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	fields, err := jsoncodec.Decode[map[string]json.RawMessage](decoder)
	if err != nil {
		return fmt.Errorf("metadata: decode map: %w: %w", ErrInvalidValue, err)
	}
	if _, empty := fields[""]; empty {
		return ErrEmptyKey
	}
	m.fields = fields
	return nil
}

func (Map) JSONSchemaModel() any { return new(map[string]any) }
