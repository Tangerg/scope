package tool

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

const inputSchemaType = "object"

var ErrInvalidDefinition = errors.New("tool: invalid definition")

// Definition is an immutable wire snapshot. Its schemas are compiled when they
// are derived or decoded, so advertising, validating and binding a tool share
// one contract and none of them recompiles it.
type Definition struct {
	Name         string            `json:"name"`
	Title        string            `json:"title,omitempty"`
	Description  string            `json:"description,omitempty"`
	InputSchema  jsonschema.Schema `json:"input_schema"`
	OutputSchema jsonschema.Schema `json:"output_schema,omitzero"`
	Effect       Effect            `json:"effect,omitzero"`
}

func (d Definition) Validate() error {
	if !d.Effect.Valid() {
		return fmt.Errorf("%w: unknown effect %q", ErrInvalidDefinition, d.Effect)
	}
	if d.Name == "" || !utf8.ValidString(d.Name) || strings.ContainsFunc(d.Name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("%w: tool name must be non-empty UTF-8 without whitespace or control characters", ErrInvalidDefinition)
	}
	if !utf8.ValidString(d.Title) || !utf8.ValidString(d.Description) {
		return fmt.Errorf("%w: title and description must be valid UTF-8", ErrInvalidDefinition)
	}
	if d.InputSchema.Type() != inputSchemaType {
		return fmt.Errorf("%w: input schema type must be %q", ErrInvalidDefinition, inputSchemaType)
	}
	return nil
}

func (d *Definition) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := d.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireDefinition)(d))
}

func (d *Definition) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireDefinition)(d), ErrInvalidDefinition, "tool definition", func(value *wireDefinition) error {
		return (*Definition)(value).Validate()
	})
}

type wireDefinition Definition

func (Definition) JSONSchemaModel() any { return wireDefinition{} }
