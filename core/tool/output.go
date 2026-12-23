package tool

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"

	corecontent "github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidOutput = errors.New("tool: invalid output")

// Output is what a tool returns. A model reads Content, or the JSON of Details
// when Content is empty.
type Output struct {
	Content []corecontent.Block `json:"content,omitempty"`
	Details json.RawMessage     `json:"details,omitzero"`
}

// NewTextOutput returns the zero Output for an empty text.
func NewTextOutput(text string) Output {
	if text == "" {
		return Output{}
	}
	return Output{Content: []corecontent.Block{{Kind: corecontent.Text, Text: text}}}
}

// NewJSONOutput keeps the encoding of value, one RFC 7493 document, unchanged.
func NewJSONOutput(value json.RawMessage) (Output, error) {
	if len(value) == 0 {
		return Output{}, fmt.Errorf("%w: details must not be empty", ErrInvalidOutput)
	}
	output := Output{Details: bytes.Clone(value)}
	if err := output.Validate(); err != nil {
		return Output{}, err
	}
	return output, nil
}

func (o Output) Clone() Output {
	clone := Output{Details: bytes.Clone(o.Details)}
	if o.Content != nil {
		clone.Content = make([]corecontent.Block, len(o.Content))
		for index := range o.Content {
			clone.Content[index] = o.Content[index].Clone()
		}
	}
	return clone
}

func (o *Output) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := jsoncodec.Encode(encoder, (*wireOutput)(o)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOutput, err)
	}
	return nil
}

func (o *Output) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireOutput)(o), ErrInvalidOutput, "tool output", nil)
}

func (o Output) Validate() error {
	for index := range o.Content {
		part := o.Content[index]
		if err := part.Validate(); err != nil {
			return fmt.Errorf("%w: content[%d]: %w", ErrInvalidOutput, index, err)
		}
	}
	if o.Details != nil && !jsontext.Value(o.Details).IsValid() {
		return fmt.Errorf("%w: details must be one valid RFC 7493 JSON document", ErrInvalidOutput)
	}
	return nil
}

// Text returns the output for a protocol that accepts only strings. It reports
// false when Content holds media.
func (o Output) Text() (string, bool) {
	if len(o.Content) == 0 {
		return string(o.Details), true
	}
	projected := make([]string, 0, len(o.Content))
	for index := range o.Content {
		if o.Content[index].Kind != corecontent.Text {
			return "", false
		}
		projected = append(projected, o.Content[index].Text)
	}
	return strings.Join(projected, ""), true
}

type wireOutput Output

func (Output) JSONSchemaModel() any { return wireOutput{} }
