package wirejson

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
)

// An enclosing encoder may control layout and escaping. Its callbacks must
// never receive private wire storage or change the types in a Core protocol.
var encoding = jsonv2.JoinOptions(
	jsonv2.WithMarshalers(nil),
	jsonv2.Deterministic(true),
	jsonv2.StringifyNumbers(false),
	jsonv2.FormatNilSliceAsNull(false),
	jsontext.PreserveRawStrings(false),
	jsontext.AllowInvalidUTF8(false),
	jsontext.AllowDuplicateNames(false),
)

// Encode borrows an addressable wire value so nested values share one encoder.
func Encode[T any](encoder *jsontext.Encoder, wire *T) error {
	return jsonv2.MarshalEncode(encoder, wire, encoding)
}
