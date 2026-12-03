package jsonschema

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
)

// The validator compares numbers exactly, so an instance keeps each number's
// original spelling instead of rounding it through float64.
var exactNumbers = jsonv2.WithUnmarshalers(jsonv2.UnmarshalFromFunc(func(decoder *jsontext.Decoder, value *any) error {
	if decoder.PeekKind() != jsontext.KindNumber {
		return errors.ErrUnsupported
	}
	number, err := decoder.ReadValue()
	if err != nil {
		return err
	}
	*value = json.Number(number)
	return nil
}))

func decodeInstance(raw []byte) (any, error) {
	var value any
	if err := jsonv2.Unmarshal(raw, &value, exactNumbers); err != nil {
		return nil, err
	}
	return value, nil
}
