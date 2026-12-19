package run

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidExecutionState = errors.New("run: invalid execution state")

// ExecutionState is an immutable envelope owned by one Execution Strategy. The
// Runtime persists and returns Payload without interpreting it. Its zero value
// is invalid.
type ExecutionState struct {
	kind    string
	payload Payload
}

// NewExecutionState freezes a Strategy value under its kind. Existing
// payloads retain their canonical bytes, including an explicit JSON null.
func NewExecutionState[T any](kind string, value T) (ExecutionState, error) {
	if !QualifiedName(kind).Valid() {
		return ExecutionState{}, fmt.Errorf("%w: kind must be a lowercase qualified name", ErrInvalidExecutionState)
	}
	payload, err := EncodePayload(value)
	if err != nil {
		return ExecutionState{}, fmt.Errorf("%w: encode: %w", ErrInvalidExecutionState, err)
	}
	return ExecutionState{kind: kind, payload: payload}, nil
}

func (e ExecutionState) Kind() string { return e.kind }

func (e ExecutionState) Payload() Payload { return e.payload }

// Decode checks the Strategy kind before decoding its payload into T. Unknown
// object members are rejected; the Strategy still validates its domain state.
func (e ExecutionState) Decode[T any](kind string) (T, error) {
	if !e.Valid() || e.kind != kind {
		var value T
		return value, fmt.Errorf("%w: expected Strategy kind %q, got %q", ErrInvalidExecutionState, kind, e.kind)
	}
	value, err := e.payload.Decode[T]()
	if err != nil {
		return value, fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
	}
	return value, nil
}

func (e ExecutionState) Valid() bool { return e.kind != "" }

func (e *ExecutionState) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !e.Valid() {
		return ErrInvalidExecutionState
	}
	return jsoncodec.Encode(encoder, &executionStateWire{Kind: e.kind, Payload: e.payload})
}

func (e *ExecutionState) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[executionStateWire](data)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidExecutionState, err)
	}
	value, err := NewExecutionState(wire.Kind, wire.Payload)
	if err != nil {
		return err
	}
	*e = value
	return nil
}

type executionStateWire struct {
	Kind    string  `json:"kind"`
	Payload Payload `json:"payload"`
}
