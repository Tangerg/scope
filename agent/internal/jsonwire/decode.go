package jsonwire

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
)

// requiredTag marks a struct member that must be present and non-null. Its
// zero value is a meaningful fact, so a missing member must not silently
// supply it. The declaration owns the rule; callers never restate the names.
const requiredTag = "required"

// memberPresent records presence without copying the value, which can contain
// an entire execution snapshot.
type memberPresent bool

func (p *memberPresent) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	*p = d.PeekKind() != 'n'
	return d.SkipValue()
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
		var fields map[string]memberPresent
		if err := jsonv2.Unmarshal(data, &fields); err != nil {
			return value, err
		}
		for _, name := range required {
			if !fields[name] {
				return value, fmt.Errorf("required JSON member %q is missing or null", name)
			}
		}
	}
	if err := jsonv2.Unmarshal(data, &value, jsonv2.RejectUnknownMembers(true)); err != nil {
		return value, err
	}
	return value, nil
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
	cached, _ := requiredByType.LoadOrStore(t, names)
	return cached.([]string)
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
