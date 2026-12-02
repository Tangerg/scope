package wirejson

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
)

// A dynamic JSON number keeps its original spelling until its consumer
// chooses a numeric representation.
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

// DecodeValue reads one strict JSON value with exact numbers at every depth.
func DecodeValue(raw []byte) (any, error) {
	var value any
	if err := jsonv2.Unmarshal(raw, &value, exactNumbers); err != nil {
		return nil, err
	}
	return value, nil
}
