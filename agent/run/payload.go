package run

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
)

// MaxPayloadBytes is the maximum encoded JSON size of an individual Agent
// input, output, Effect, Signal, or settlement payload. Both the supplied bytes
// and the canonical encoding must fit. Canonical payloads use RFC 7493 JSON,
// omit whitespace, sort object names by UTF-16 code units (RFC 8785 section
// 3.2.3), preserve number literals verbatim, and escape <, >, &, U+2028 and
// U+2029. Strings otherwise use their shortest JSON encoding. Digests over
// payloads and persisted payload bytes use this form; this is not RFC 8785
// number canonicalization.
const MaxPayloadBytes = 64 << 20

const nullJSON = "null"

// nullPayload is the result of an Effect whose outcome is unknown.
var nullPayload = Payload{data: json.RawMessage(nullJSON)}

var ErrInvalidPayload = errors.New("run: invalid payload")

// ErrPayloadTooLarge reports an encoding over MaxPayloadBytes, letting a caller
// that reuses this encoding as an admission bound tell an undeliverable payload
// from an otherwise invalid one.
var ErrPayloadTooLarge = errors.New("run: payload exceeds the maximum encoded size")

// Payload is an immutable canonical JSON value. Its zero value is invalid.
// ParsePayload and EncodePayload copy and normalize their input. Descriptor
// schemas define its role as Process input or final output; streamed Deltas
// never become final output implicitly.
type Payload struct {
	data json.RawMessage
}

func ParsePayload(data json.RawMessage) (Payload, error) {
	return normalizePayload(data, MaxPayloadBytes, true)
}

// EncodePayload strictly encodes a typed value into an independently owned Payload.
// Invalid UTF-8 and duplicate JSON names are rejected, including custom codec
// output. Custom codecs are responsible for preserving their source values.
func EncodePayload[T any](value T) (Payload, error) {
	data, err := jsonv2.Marshal(value, jsonv2.Deterministic(true))
	if err != nil {
		return Payload{}, fmt.Errorf("%w: encode: %w", ErrInvalidPayload, err)
	}
	return normalizePayload(data, MaxPayloadBytes, false)
}

// Decode strictly decodes p into a typed value. Unknown object fields are
// rejected when T is a struct.
func (p Payload) Decode[T any]() (T, error) {
	value, err := jsonwire.Decode[T](p.data)
	if err != nil {
		return value, fmt.Errorf("%w: decode: %w", ErrInvalidPayload, err)
	}
	return value, nil
}

// JSON returns an independently owned JSON representation.
func (p Payload) JSON() json.RawMessage { return bytes.Clone(p.data) }

// IsZero distinguishes an absent optional payload from an explicit JSON null.
func (p Payload) IsZero() bool { return !p.Valid() }

// Equal reports whether both payloads hold the same canonical JSON. Every
// constructor normalizes its input, so equal values have identical bytes; two
// absent payloads are equal.
func (p Payload) Equal(other Payload) bool { return bytes.Equal(p.data, other.data) }

func (p Payload) Valid() bool { return len(p.data) > 0 }

// Size is the length of the canonical encoding, the measure MaxPayloadBytes and
// every derived admission bound limit.
func (p Payload) Size() int { return len(p.data) }

func (Payload) JSONSchemaModel() any { return json.RawMessage{} }

func (p Payload) MarshalJSON() ([]byte, error) {
	if !p.Valid() {
		return nil, ErrInvalidPayload
	}
	return p.JSON(), nil
}

// MarshalJSONTo lets the encoder read the immutable bytes directly. Only
// callers taking ownership of a byte slice need an independent copy.
func (p Payload) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !p.Valid() {
		return ErrInvalidPayload
	}
	return encoder.WriteValue(jsontext.Value(p.data))
}

func (p *Payload) UnmarshalJSON(data []byte) error {
	value, err := ParsePayload(data)
	if err != nil {
		return err
	}
	*p = value
	return nil
}

func normalizePayload(data []byte, limit int, copyInput bool) (Payload, error) {
	if len(data) == 0 {
		return Payload{}, fmt.Errorf("%w: JSON value is empty", ErrInvalidPayload)
	}
	if len(data) > limit {
		return Payload{}, fmt.Errorf("%w: %w: %d bytes exceeds %d", ErrInvalidPayload, ErrPayloadTooLarge, len(data), limit)
	}
	// Format can rewrite the buffer. JSON marshaling already returns owned bytes.
	if copyInput {
		data = bytes.Clone(data)
	}
	normalized := jsontext.Value(data)
	if err := normalized.Format(jsontext.ReorderRawObjects(true), jsontext.EscapeForHTML(true), jsontext.EscapeForJS(true)); err != nil {
		return Payload{}, fmt.Errorf("%w: JSON value is not valid RFC 7493 JSON: %w", ErrInvalidPayload, err)
	}
	if len(normalized) > limit {
		return Payload{}, fmt.Errorf("%w: %w: normalized %d bytes exceeds %d", ErrInvalidPayload, ErrPayloadTooLarge, len(normalized), limit)
	}
	return Payload{data: json.RawMessage(normalized)}, nil
}
