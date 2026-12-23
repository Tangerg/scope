package tool

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidInputRequest = errors.New("tool: invalid input request")

const MaxInputBytes = 1 << 20

// InputRequest asks for input from outside a call: a prompt, the schema of the
// answer, and the state with which the tool continues.
type InputRequest struct {
	config InputRequestConfig
}

type InputRequestConfig struct {
	Prompt            json.RawMessage   `json:"prompt"`
	ResponseSchema    jsonschema.Schema `json:"response_schema"`
	ContinuationState json.RawMessage   `json:"continuation_state"`
}

// NewInputRequest validates config. A tool asks before it has external effects,
// or keeps enough state to continue without repeating them.
func NewInputRequest(config InputRequestConfig) (InputRequest, error) {
	var err error
	config.Prompt, err = parseInputJSON(config.Prompt)
	if err != nil {
		return InputRequest{}, fmt.Errorf("%w: prompt: %w", ErrInvalidInputRequest, err)
	}
	if !config.ResponseSchema.Valid() {
		return InputRequest{}, fmt.Errorf("%w: response schema: %w", ErrInvalidInputRequest, jsonschema.ErrInvalid)
	}
	config.ContinuationState, err = parseInputJSON(config.ContinuationState)
	if err != nil {
		return InputRequest{}, fmt.Errorf("%w: continuation state: %w", ErrInvalidInputRequest, err)
	}
	return InputRequest{config: config}, nil
}

func (i InputRequest) Valid() bool {
	return i.config.ResponseSchema.Valid()
}

func (i *InputRequest) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !i.Valid() {
		return ErrInvalidInputRequest
	}
	return jsoncodec.Encode(encoder, &i.config)
}

func (i *InputRequest) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	config, err := jsoncodec.Decode[InputRequestConfig](decoder)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidInputRequest, err)
	}
	request, err := NewInputRequest(config)
	if err != nil {
		return err
	}
	*i = request
	return nil
}

// Continuation validates response against the response schema. Pass the result
// to [Contract.Prepare] for the same call.
func (i InputRequest) Continuation(response json.RawMessage) (Continuation, error) {
	if !i.Valid() {
		return Continuation{}, ErrInvalidInputRequest
	}
	input, err := parseInputJSON(response)
	if err != nil {
		return Continuation{}, fmt.Errorf("%w: response: %w", ErrInvalidInputRequest, err)
	}
	if err := i.config.ResponseSchema.Validate(input); err != nil {
		return Continuation{}, fmt.Errorf("%w: response: %w", ErrInvalidInputRequest, err)
	}
	return Continuation{state: i.config.ContinuationState, response: input}, nil
}

// Equal compares the prompt, the response schema, and the state.
func (i InputRequest) Equal(other InputRequest) bool {
	return i.config.ResponseSchema.Equal(other.config.ResponseSchema) &&
		bytes.Equal(i.config.Prompt, other.config.Prompt) &&
		bytes.Equal(i.config.ContinuationState, other.config.ContinuationState)
}

func (i InputRequest) Prompt() json.RawMessage           { return bytes.Clone(i.config.Prompt) }
func (i InputRequest) ResponseSchema() jsonschema.Schema { return i.config.ResponseSchema }
func (i InputRequest) State() json.RawMessage            { return bytes.Clone(i.config.ContinuationState) }

func (InputRequest) JSONSchemaModel() any { return InputRequestConfig{} }

// Continuation holds the state of an [InputRequest] and the validated answer.
type Continuation struct {
	state    json.RawMessage
	response json.RawMessage
}

func (c Continuation) State() json.RawMessage    { return bytes.Clone(c.state) }
func (c Continuation) Response() json.RawMessage { return bytes.Clone(c.response) }
func (c Continuation) valid() bool               { return len(c.state) > 0 && len(c.response) > 0 }

func parseInputJSON(data json.RawMessage) (json.RawMessage, error) {
	if len(data) == 0 || len(data) > MaxInputBytes {
		return nil, fmt.Errorf("JSON value must contain at most %d bytes", MaxInputBytes)
	}
	value, err := jsontext.AppendFormat(nil, data, jsontext.ReorderRawObjects(true), jsontext.EscapeForHTML(true), jsontext.EscapeForJS(true))
	if err != nil {
		return nil, err
	}
	if len(value) > MaxInputBytes {
		return nil, fmt.Errorf("normalized JSON value exceeds %d bytes", MaxInputBytes)
	}
	return value, nil
}
