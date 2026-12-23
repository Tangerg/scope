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

// Map holds JSON values by name. The zero value accepts writes and encodes as
// null; [NewMap] returns a present empty object. Assignment shares the entries;
// [Map.Clone] does not.
type Map struct {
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

// Raw returns a copy of the encoded value, or nil when key is missing.
func (m Map) Raw(key string) json.RawMessage { return bytes.Clone(m.fields[key]) }

// RawValues returns copies of the values as json.RawMessage, which keeps
// numbers exact in an SDK that encodes json.Number as a string.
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

// Set stores the encoding of value. Raw JSON keeps its escapes and the spelling
// of its numbers.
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

// SetCoreFields adds the fields Core owns to a native object. It returns
// [ErrCoreOwnedField] when m already has one of them, even one Core leaves
// unset.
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

// Merge copies the entries of source over m. An empty source changes nothing,
// not even whether m is null.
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

// Decode returns the value under key and whether it is present. Numbers decoded
// into any become [json.Number]. Unlike [Extensions.Decode] it ignores members
// that T does not declare.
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

// Value decodes the value under key with json.Number at every depth. A missing
// key and JSON null both return nil; Has tells them apart.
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

// Values decodes every entry like [Map.Value].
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

// Equal compares the encoded entries. Null differs from an empty object.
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
