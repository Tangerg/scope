package jsoncodec

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
)

var encoding = jsonv2.JoinOptions(
	json.CallMethodsWithLegacySemantics(false),
	json.FormatByteArrayAsArray(false),
	json.FormatBytesWithLegacySemantics(false),
	json.FormatDurationAsNano(false),
	json.OmitEmptyWithLegacySemantics(false),
	json.StringifyWithLegacySemantics(false),
	jsonv2.Deterministic(true),
	jsonv2.StringifyNumbers(false),
	jsonv2.OmitZeroStructFields(false),
	jsonv2.FormatNilMapAsNull(false),
	jsonv2.FormatNilSliceAsNull(false),
	jsontext.CanonicalizeRawInts(false),
	jsontext.CanonicalizeRawFloats(false),
	jsontext.AllowInvalidUTF8(false),
	jsontext.AllowDuplicateNames(false),
)

// With a nil set of marshalers, json/v2 panics on a value of type any.
var encodingWithoutCallbacks = jsonv2.JoinOptions(encoding, jsonv2.WithMarshalers(new(jsonv2.Marshalers)))

func Encode[T any](encoder *jsontext.Encoder, wire *T) error {
	if callbacks, _ := jsonv2.GetOption(encoder.Options(), jsonv2.WithMarshalers); callbacks != nil {
		return jsonv2.MarshalEncode(encoder, wire, encodingWithoutCallbacks)
	}
	return jsonv2.MarshalEncode(encoder, wire, encoding)
}

// WriteValue writes value, which must be valid JSON, with the original spelling
// of its numbers.
func WriteValue(encoder *jsontext.Encoder, value json.RawMessage) error {
	options := encoder.Options()
	integers, _ := jsonv2.GetOption(options, jsontext.CanonicalizeRawInts)
	floats, _ := jsonv2.GetOption(options, jsontext.CanonicalizeRawFloats)
	if integers || floats {
		return Encode(encoder, new(value))
	}
	return encoder.WriteValue(jsontext.Value(value))
}
