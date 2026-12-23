package metadata

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// ErrCoreOwnedField reports an open native object that sets a field Core owns,
// such as the model or the input.
var ErrCoreOwnedField = errors.New("metadata: extension field is owned by Core")

// CoreField is a member of a native object that Core supplies. A zero Value is
// an unset option; a pointer to zero is a set one.
type CoreField struct {
	Name  string
	Value any
}

// Extensions holds settings under namespace/name keys, where the namespace is a
// provider's identity. Null and an empty object both decode to the zero value.
type Extensions struct {
	values Map
}

func (e *Extensions) Set(key string, value any) error {
	if e == nil {
		return ErrNilMap
	}
	if err := validateExtensionKey(key); err != nil {
		return err
	}
	return e.values.Set(key, value)
}

// Decode returns the extension under key and whether it is present. Null, and a
// member that T does not declare, are errors. An open T such as a map accepts
// any member.
func (e Extensions) Decode[T any](key string) (T, bool, error) {
	var zero T
	if err := validateExtensionKey(key); err != nil {
		return zero, false, err
	}
	raw := jsontext.Value(e.values.Raw(key))
	if raw == nil {
		return zero, false, nil
	}
	if raw.Kind() == jsontext.KindNull {
		return zero, true, fmt.Errorf("metadata: extension %q must not be null", key)
	}
	var value T
	if err := jsonv2.Unmarshal(raw, &value, projectionNumbers, jsonv2.RejectUnknownMembers(true)); err != nil {
		return zero, true, fmt.Errorf("metadata: extension %q: %w", key, err)
	}
	return value, true, nil
}

// Merge copies the entries of source over e.
func (e *Extensions) Merge(source Extensions) {
	e.values.Merge(source.values)
}

func (e Extensions) Clone() Extensions {
	return Extensions{values: e.values.Clone()}
}

func (e Extensions) Equal(other Extensions) bool {
	return e.values.Equal(other.values)
}

func (e Extensions) IsZero() bool { return e.values.IsZero() }

func (e *Extensions) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return jsoncodec.Encode(encoder, &e.values)
}

func (e *Extensions) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	var values Map
	if err := values.UnmarshalJSONFrom(decoder); err != nil {
		return fmt.Errorf("metadata: decode extensions: %w", err)
	}
	if values.Len() == 0 {
		values = Map{}
	}
	for key := range values.Keys() {
		if err := validateExtensionKey(key); err != nil {
			return err
		}
	}
	e.values = values
	return nil
}

// ValidateExtensionNamespace checks a provider's identity, so that the provider
// can always name its extension keys.
func ValidateExtensionNamespace(namespace string) error {
	if !validExtensionSegment(namespace) {
		return fmt.Errorf("metadata: extension namespace %q must be non-empty letters, digits, '.', '_' or '-'", namespace)
	}
	return nil
}

func validateExtensionKey(key string) error {
	namespace, name, _ := strings.Cut(key, "/")
	if !validExtensionSegment(namespace) || !validExtensionSegment(name) {
		return fmt.Errorf("metadata: extension key %q must use namespace/name", key)
	}
	return nil
}

func validExtensionSegment(segment string) bool {
	if segment == "" {
		return false
	}
	for _, r := range segment {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func (Extensions) JSONSchemaModel() any { return Map{} }
