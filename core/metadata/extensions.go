package metadata

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/Tangerg/scope/core/internal/wirejson"
)

// ErrCoreOwnedField marks an extension that sets a field Core already owns,
// such as the model or the input. Every provider rejects that override before
// I/O with this one error, so callers match it rather than provider wording.
var ErrCoreOwnedField = errors.New("metadata: extension field is owned by Core")

// Extensions holds namespaced settings. With no keys there is no override,
// so null and an empty object both decode to the zero value.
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

func (e Extensions) Decode[T any](key string) (T, bool, error) {
	if err := validateExtensionKey(key); err != nil {
		var zero T
		return zero, false, err
	}
	return e.values.Decode[T](key)
}

// Merge copies source over e. Set and UnmarshalJSONFrom are the only writers of an
// Extensions value and each admits what it writes, so neither side is checked again.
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
	return wirejson.Encode(encoder, &e.values)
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

// ValidateExtensionNamespace admits the namespace half of an extension key.
// A binding applies it to its provider identity at construction, so a provider
// it accepts can always name its extension keys.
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
