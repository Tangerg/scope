package jsoncodec

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
)

// The protocol owns nested fields, even when its caller supplies permissive
// options or callbacks for otherwise ordinary Go types.
var decoding = jsonv2.JoinOptions(
	jsonv2.DefaultOptionsV2(),
	jsonv2.StringifyNumbers(false),
	jsonv2.RejectUnknownMembers(true),
	jsonv2.WithUnmarshalers(NumbersAs[json.Number]()),
)

// Decode consumes one strict wire value on the enclosing decoder. Like
// [Unmarshal], it never returns a partially decoded value on failure.
func Decode[T any](decoder *jsontext.Decoder) (T, error) {
	var value T
	if err := jsonv2.UnmarshalDecode(decoder, &value, decoding); err != nil {
		var zero T
		return zero, err
	}
	return value, nil
}

// Admit replaces dst only after a non-null wire value passes admission. T is
// the wire type, so decoding it bypasses the domain value's own JSON method.
// A nil validate means the fields have no additional cross-field constraints.
func Admit[T any](decoder *jsontext.Decoder, dst *T, invalid error, name string, validate func(*T) error) error {
	kind := decoder.PeekKind()
	var candidate T
	if err := jsonv2.UnmarshalDecode(decoder, &candidate, decoding); err != nil {
		return fmt.Errorf("%w: decode %s: %w", invalid, name, err)
	}
	if kind == jsontext.KindNull {
		return fmt.Errorf("%w: %s must not be null", invalid, name)
	}
	if validate != nil {
		if err := validate(&candidate); err != nil {
			return err
		}
	}
	*dst = candidate
	return nil
}

// NumbersAs decodes numbers in dynamically typed JSON into N, including inside
// arrays and objects. N must retain the number's original spelling, as
// [json.Number] and some SDK-specific number types do.
func NumbersAs[N ~string]() *jsonv2.Unmarshalers {
	return jsonv2.UnmarshalFromFunc(func(decoder *jsontext.Decoder, value *any) error {
		if decoder.PeekKind() != jsontext.KindNumber {
			return errors.ErrUnsupported
		}
		number, err := decoder.ReadValue()
		if err != nil {
			return err
		}
		*value = N(number)
		return nil
	})
}

// Unmarshal admits a complete strict JSON document. Numbers decoded into
// any keep their original spelling as [json.Number]. On failure the result
// is the zero value, even if a nested decoder made partial progress.
func Unmarshal[T any](raw []byte) (T, error) {
	var value T
	if err := jsonv2.Unmarshal(raw, &value, decoding); err != nil {
		var zero T
		return zero, err
	}
	return value, nil
}
