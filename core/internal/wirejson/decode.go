// Package wirejson encodes and decodes strict Core wire values.
package wirejson

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
)

// The protocol owns nested fields, even when its caller supplies permissive
// options or callbacks for otherwise ordinary Go types.
var decoding = jsonv2.JoinOptions(
	jsonv2.DefaultOptionsV2(),
	jsonv2.StringifyNumbers(false),
	jsonv2.RejectUnknownMembers(true),
	jsonv2.WithUnmarshalers(nil),
)

// Decode consumes one strict wire value on the enclosing decoder.
func Decode[T any](decoder *jsontext.Decoder, wire *T) error {
	return jsonv2.UnmarshalDecode(decoder, wire, decoding)
}

// Admit replaces dst only after the full wire value passes admission. T is
// the wire type, so decoding it bypasses the domain value's own JSON method.
func Admit[T any](decoder *jsontext.Decoder, dst *T, invalid error, name string, validate func(*T) error) error {
	var candidate T
	if err := Decode(decoder, &candidate); err != nil {
		return fmt.Errorf("%w: decode %s: %w", invalid, name, err)
	}
	if err := validate(&candidate); err != nil {
		return err
	}
	*dst = candidate
	return nil
}
