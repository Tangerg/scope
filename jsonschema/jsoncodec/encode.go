package jsoncodec

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
)

// The caller controls layout and escaping. Required zero values, exact
// numbers and access to private wire storage belong to the protocol.
var encoding = jsonv2.JoinOptions(
	jsonv2.WithMarshalers(nil),
	jsonv2.Deterministic(true),
	jsonv2.StringifyNumbers(false),
	jsonv2.OmitZeroStructFields(false),
	jsonv2.FormatNilMapAsNull(false),
	jsonv2.FormatNilSliceAsNull(false),
	jsontext.CanonicalizeRawInts(false),
	jsontext.CanonicalizeRawFloats(false),
	jsontext.PreserveRawStrings(false),
	jsontext.AllowInvalidUTF8(false),
	jsontext.AllowDuplicateNames(false),
)

// Encode borrows an addressable wire value so nested values share one encoder.
func Encode[T any](encoder *jsontext.Encoder, wire *T) error {
	return jsonv2.MarshalEncode(encoder, wire, encoding)
}

// WriteValue writes an already admitted JSON value, preserving its numbers.
// WriteValue on the encoder avoids a second trip through reflection. Only
// canonicalization would reinterpret the numbers through float64.
func WriteValue(encoder *jsontext.Encoder, value json.RawMessage) error {
	options := encoder.Options()
	integers, _ := jsonv2.GetOption(options, jsontext.CanonicalizeRawInts)
	floats, _ := jsonv2.GetOption(options, jsontext.CanonicalizeRawFloats)
	if integers || floats {
		return Encode(encoder, new(value))
	}
	return encoder.WriteValue(jsontext.Value(value))
}
