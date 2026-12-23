package run

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidExecutionState = errors.New("run: invalid execution state")

// ExecutionState is what an Execution saves of itself: a value under a kind
// that names its format. The Runtime does not interpret it. The zero value is
// invalid.
type ExecutionState struct {
	kind    string
	payload Payload
}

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

// Decode returns the value. Another kind or an unknown object member is an
// error.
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

func (e *ExecutionState) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[executionStateWire](decoder)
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
