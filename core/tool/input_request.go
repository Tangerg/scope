package tool

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/internal/wirejson"
	"github.com/Tangerg/scope/jsonschema"
)

var ErrInvalidInputRequest = errors.New("tool: invalid input request")

const MaxInputBytes = 1 << 20

// InputRequest freezes the prompt, answer contract, and Tool-owned checkpoint.
// The driving runtime binds it to one logical call and owns its wait identity.
type InputRequest struct {
	config InputRequestConfig
}

// InputRequestConfig is the complete wire contract of a checkpoint.
type InputRequestConfig struct {
	Prompt            json.RawMessage   `json:"prompt"`
	ResponseSchema    jsonschema.Schema `json:"response_schema"`
	ContinuationState json.RawMessage   `json:"continuation_state"`
}

// NewInputRequest validates and freezes a re-entry checkpoint. A Tool must
// request input before external effects, or retain enough state for safe re-entry.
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
	return wirejson.Encode(encoder, &i.config)
}

func (i *InputRequest) UnmarshalJSON(data []byte) error {
	var config InputRequestConfig
	if err := jsonv2.Unmarshal(data, &config, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidInputRequest, err)
	}
	request, err := NewInputRequest(config)
	if err != nil {
		return err
	}
	*i = request
	return nil
}

// Continuation validates an answer against this exact request and freezes the
// state and answer to pass explicitly to Contract.Prepare for the same call.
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
	// The checkpoint was frozen on admission and both State methods return copies.
	return Continuation{state: i.config.ContinuationState, response: input}, nil
}

// Equal reports whether both requests ask the same question of the same call.
// Construction normalizes every member, so equal requests have equal bytes.
func (i InputRequest) Equal(other InputRequest) bool {
	return i.config.ResponseSchema.Equal(other.config.ResponseSchema) &&
		bytes.Equal(i.config.Prompt, other.config.Prompt) &&
		bytes.Equal(i.config.ContinuationState, other.config.ContinuationState)
}

func (i InputRequest) Prompt() json.RawMessage           { return bytes.Clone(i.config.Prompt) }
func (i InputRequest) ResponseSchema() jsonschema.Schema { return i.config.ResponseSchema }
func (i InputRequest) State() json.RawMessage            { return bytes.Clone(i.config.ContinuationState) }

func (InputRequest) JSONSchemaModel() any { return InputRequestConfig{} }

// Continuation is the immutable checkpoint and validated answer for one logical
// call. Passing a context does not pass this business input.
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
