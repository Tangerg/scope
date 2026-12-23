package jsoncodec

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
)

var decoding = jsonv2.JoinOptions(
	jsonv2.DefaultOptionsV2(),
	jsonv2.StringifyNumbers(false),
	jsonv2.RejectUnknownMembers(true),
	jsonv2.WithUnmarshalers(NumbersAs[json.Number]()),
)

// Decode reads the next value of decoder. A null decodes to the zero value, so
// use a pointer type to tell it apart.
func Decode[T any](decoder *jsontext.Decoder) (T, error) {
	var value T
	if err := jsonv2.UnmarshalDecode(decoder, &value, decoding); err != nil {
		var zero T
		return zero, err
	}
	return value, nil
}

// Admit sets *dst to the next value of decoder if the value is not null and
// passes validate, which may be nil. Otherwise *dst keeps its value. A null and
// a decoding error wrap invalid and mention name; an error of validate is
// returned as it is.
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

// NumbersAs decodes each number held by an any, at any depth, as an N with the
// number's original spelling.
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

// Unmarshal decodes raw, which must hold exactly one JSON value.
func Unmarshal[T any](raw []byte) (T, error) {
	var value T
	if err := jsonv2.Unmarshal(raw, &value, decoding); err != nil {
		var zero T
		return zero, err
	}
	return value, nil
}
