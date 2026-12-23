package run

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// MaxPayloadBytes bounds the JSON of a Payload, both as given and in canonical
// form.
const MaxPayloadBytes = 64 << 20

var ErrInvalidPayload = errors.New("run: invalid payload")

// ErrPayloadTooLarge reports JSON larger than MaxPayloadBytes.
var ErrPayloadTooLarge = errors.New("run: payload exceeds the maximum encoded size")

// Payload is an immutable JSON value in canonical form: RFC 7493 JSON without
// whitespace, with object names sorted by UTF-16 code units (RFC 8785 section
// 3.2.3), numbers spelled as given, and <, >, &, U+2028, and U+2029 escaped.
// The zero value is no payload at all, which is not JSON null.
type Payload struct {
	data    json.RawMessage
	checked jsonschema.WeakSchema
}

func ParsePayload(data json.RawMessage) (Payload, error) {
	return normalizePayload(nil, data, MaxPayloadBytes)
}

// EncodePayload rejects invalid UTF-8 and duplicate object names, also in the
// output of a custom marshaler.
func EncodePayload[T any](value T) (Payload, error) {
	if p, ok := any(value).(Payload); ok {
		if !p.Valid() {
			return Payload{}, ErrInvalidPayload
		}
		return p, nil
	}
	data, err := jsonv2.Marshal(value, jsonv2.Deterministic(true))
	if err != nil {
		return Payload{}, fmt.Errorf("%w: encode: %w", ErrInvalidPayload, err)
	}
	return normalizePayload(data[:0], data, MaxPayloadBytes)
}

// Decode rejects unknown object members. A number decoded into an any is a
// [json.Number].
func (p Payload) Decode[T any]() (T, error) {
	var result T
	if target, ok := any(&result).(*Payload); ok {
		if !p.Valid() {
			return result, ErrInvalidPayload
		}
		*target = p
		return result, nil
	}
	value, err := jsonwire.Decode[T](p.JSON())
	if err != nil {
		return value, fmt.Errorf("%w: decode: %w", ErrInvalidPayload, err)
	}
	return value, nil
}

// CheckedAgainst returns p if it satisfies schema. Checking the result against
// the same schema again costs nothing.
func (p Payload) CheckedAgainst(schema jsonschema.Schema) (Payload, error) {
	if p.checked.Value().Equal(schema) {
		return p, nil
	}
	if err := schema.Validate(p.data); err != nil {
		return Payload{}, err
	}
	p.checked = schema.Weak()
	return p, nil
}

func (p Payload) digest() Digest { return ComputeDigest(p.data) }

// JSON returns a copy of the canonical form.
func (p Payload) JSON() json.RawMessage { return bytes.Clone(p.data) }

// Equal reports whether both have the same canonical form. Two zero Payloads
// are equal.
func (p Payload) Equal(other Payload) bool { return bytes.Equal(p.data, other.data) }

func (p Payload) Valid() bool { return len(p.data) > 0 }

// Size returns the length of the canonical form.
func (p Payload) Size() int { return len(p.data) }

func (Payload) JSONSchemaModel() any { return json.RawMessage{} }

func (p *Payload) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !p.Valid() {
		return ErrInvalidPayload
	}
	return jsoncodec.WriteValue(encoder, p.data)
}

func (p *Payload) UnmarshalJSON(data []byte) error {
	value, err := ParsePayload(data)
	if err != nil {
		return err
	}
	*p = value
	return nil
}

func normalizePayload(dst, data []byte, limit int) (Payload, error) {
	if len(data) == 0 {
		return Payload{}, fmt.Errorf("%w: JSON value is empty", ErrInvalidPayload)
	}
	if len(data) > limit {
		return Payload{}, fmt.Errorf("%w: %w: %d bytes exceeds %d", ErrInvalidPayload, ErrPayloadTooLarge, len(data), limit)
	}
	normalized, err := jsontext.AppendFormat(dst, data, jsontext.ReorderRawObjects(true), jsontext.EscapeForHTML(true), jsontext.EscapeForJS(true))
	if err != nil {
		return Payload{}, fmt.Errorf("%w: JSON value is not valid RFC 7493 JSON: %w", ErrInvalidPayload, err)
	}
	if len(normalized) > limit {
		return Payload{}, fmt.Errorf("%w: %w: normalized %d bytes exceeds %d", ErrInvalidPayload, ErrPayloadTooLarge, len(normalized), limit)
	}
	return Payload{data: normalized}, nil
}
