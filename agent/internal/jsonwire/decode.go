package jsonwire

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// requiredTag marks a struct member that must be present and non-null. Its
// zero value is a meaningful fact, so a missing member must not silently
// supply it. The declaration owns the rule; callers never restate the names.
const requiredTag = "required"

// Only missing names need storage. Skip complete values (possibly entire
// snapshots) and leave unknown-member and type checking to the typed decode.
type missingMembers []string

func (m *missingMembers) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	start, err := decoder.ReadToken()
	if err != nil {
		return err
	}
	if start.Kind() != jsontext.KindBeginObject {
		return errors.New("expected a JSON object")
	}
	for decoder.PeekKind() != jsontext.KindEndObject {
		name, err := decoder.ReadToken()
		if err != nil {
			return err
		}
		if decoder.PeekKind() != jsontext.KindNull {
			if index := slices.Index(*m, name.String()); index >= 0 {
				*m = slices.Delete(*m, index, index+1)
			}
		}
		if err := decoder.SkipValue(); err != nil {
			return err
		}
	}
	_, endErr := decoder.ReadToken()
	return endErr
}

// Decode strictly decodes data into T: unknown and duplicate members are
// rejected, and every member of T tagged `jsonwire:"required"` must be present
// and non-null. Tags of a nested struct bind only when that struct's own
// UnmarshalJSON decodes through Decode; Decode never descends into it.
func Decode[T any](data []byte) (T, error) {
	var value T
	if len(data) == 0 {
		return value, errors.New("JSON value is empty")
	}
	if required := requiredMembers(reflect.TypeFor[T]()); len(required) != 0 {
		missing := missingMembers(slices.Clone(required))
		if err := jsonv2.Unmarshal(data, &missing); err != nil {
			return value, err
		}
		if len(missing) != 0 {
			return value, fmt.Errorf("required JSON member %q is missing or null", missing[0])
		}
	}
	return jsoncodec.Unmarshal[T](data)
}

// DecodeInto replaces dst only after the complete wire value is admitted.
func DecodeInto[T any](data []byte, dst *T) error {
	value, err := Decode[T](data)
	if err == nil {
		*dst = value
	}
	return err
}

var requiredByType sync.Map

// requiredMembers lists the JSON names of t's required members, including
// those of embedded structs whose members JSON inlines.
func requiredMembers(t reflect.Type) []string {
	if cached, found := requiredByType.Load(t); found {
		return cached.([]string)
	}
	names := requiredFields(t)
	cached, _ := requiredByType.LoadOrStore(t, names)
	return cached.([]string)
}

func requiredFields(t reflect.Type) []string {
	// The declaration belongs to the record, regardless of the destination
	// pointer depth. A recursive pointer type never reaches a record.
	seen := make(map[reflect.Type]bool)
	for t.Kind() == reflect.Pointer {
		if seen[t] {
			return nil
		}
		seen[t] = true
		t = t.Elem()
	}
	var names []string
	if t.Kind() == reflect.Struct {
		for field := range t.Fields() {
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if field.Anonymous && name == "" && field.Type.Kind() == reflect.Struct {
				names = append(names, requiredMembers(field.Type)...)
				continue
			}
			if field.Tag.Get("jsonwire") == requiredTag {
				names = append(names, name)
			}
		}
	}
	return names
}

// ExactlyOne checks the presence of the mutually exclusive members of a
// union before the decoder publishes its single value.
func ExactlyOne(present ...bool) bool {
	found := false
	for _, set := range present {
		if set && found {
			return false
		}
		found = found || set
	}
	return found
}
