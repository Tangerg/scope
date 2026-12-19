package chat

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/internal/ptr"
	"github.com/Tangerg/scope/core/internal/wirejson"
	corejsonschema "github.com/Tangerg/scope/jsonschema"
)

var (
	ErrInvalidOutputFormat = errors.New("chat: invalid output format")
	// ErrUnsupportedOutputFormat lets a provider reject a valid portable format
	// that its native endpoint cannot enforce.
	ErrUnsupportedOutputFormat = errors.New("chat: unsupported output format")
)

type OutputFormatType string

const (
	OutputFormatText       OutputFormatType = "text"
	OutputFormatJSON       OutputFormatType = "json"
	OutputFormatJSONSchema OutputFormatType = "json_schema"
)

var formatTypes = OutputFormat{}.JSONSchemaConstraints().Union

func (OutputFormatType) JSONSchemaEnum() []string { return formatTypes.Values() }

// OutputFormat is the requested representation. Only OutputFormatJSONSchema
// carries a name, optional description and immutable compiled schema. Its schema
// document must be an object, even if the requested output is a scalar.
type OutputFormat struct {
	Type        OutputFormatType      `json:"type"`
	Name        string                `json:"name,omitempty" jsonschema:"minLength=1"`
	Description string                `json:"description,omitempty"`
	Schema      corejsonschema.Schema `json:"schema,omitzero"`
}

func NewOutputFormat(formatType OutputFormatType) (OutputFormat, error) {
	format := OutputFormat{Type: formatType}
	if err := format.Validate(); err != nil {
		return OutputFormat{}, fmt.Errorf("chat: create output format: %w", err)
	}
	return format, nil
}

type JSONSchemaConfig struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

// NewJSONSchemaOutputFormat compiles a caller-supplied schema document once.
func NewJSONSchemaOutputFormat(config JSONSchemaConfig) (OutputFormat, error) {
	schema, err := corejsonschema.Parse(config.Schema)
	if err != nil {
		return OutputFormat{}, fmt.Errorf("%w: json_schema schema: %w", ErrInvalidOutputFormat, err)
	}
	format := OutputFormat{
		Type:        OutputFormatJSONSchema,
		Name:        config.Name,
		Description: config.Description,
		Schema:      schema,
	}
	if err := format.Validate(); err != nil {
		return OutputFormat{}, fmt.Errorf("chat: create JSON Schema output format: %w", err)
	}
	return format, nil
}

func (o *OutputFormat) Clone() *OutputFormat {
	return ptr.Clone(o)
}

// SchemaAs projects the schema document into an independently owned provider value.
func (o *OutputFormat) SchemaAs[T any]() (T, error) {
	var zero T
	if o == nil {
		return zero, fmt.Errorf("%w: nil receiver", ErrInvalidOutputFormat)
	}
	if err := o.Validate(); err != nil {
		return zero, err
	}
	if o.Type != OutputFormatJSONSchema {
		return zero, fmt.Errorf("%w: %s output has no schema", ErrInvalidOutputFormat, o.Type)
	}
	var schema T
	raw := o.Schema.JSON()
	if result, ok := any(&schema).(*json.RawMessage); ok {
		*result = raw
		return schema, nil
	}
	if err := jsonv2.Unmarshal(raw, &schema); err != nil {
		return zero, fmt.Errorf("chat: decode output schema: %w", err)
	}
	return schema, nil
}

func (OutputFormat) JSONSchemaConstraints() corejsonschema.Constraints {
	return corejsonschema.Constraints{Union: &corejsonschema.TaggedUnion{Discriminator: "type", Variants: []corejsonschema.Variant{
		{Value: string(OutputFormatText)},
		{Value: string(OutputFormatJSON)},
		{Value: string(OutputFormatJSONSchema), Required: []string{"name", "schema"}, Optional: []string{"description"}},
	}}}
}

func (o OutputFormat) Validate() error {
	fields := make([]string, 0, 3)
	if o.Name != "" {
		fields = append(fields, "name")
	}
	if o.Schema.Valid() {
		fields = append(fields, "schema")
	}
	if o.Description != "" {
		fields = append(fields, "description")
	}

	if !formatTypes.Matches(string(o.Type), fields...) {
		return fmt.Errorf("%w: schema fields do not match type %q", ErrInvalidOutputFormat, o.Type)
	}
	if o.Type == OutputFormatJSONSchema {
		return o.validateJSONSchema()
	}
	return nil
}

// The only valid schema documents other than objects are the two booleans.
// A document's "type" keyword describes instances, not the document itself.
var (
	trueSchema  = corejsonschema.MustParse([]byte("true"))
	falseSchema = corejsonschema.MustParse([]byte("false"))
)

func (o OutputFormat) validateJSONSchema() error {
	if !utf8.ValidString(o.Name) || !utf8.ValidString(o.Description) {
		return fmt.Errorf("%w: json_schema name and description must be valid UTF-8", ErrInvalidOutputFormat)
	}
	if strings.TrimSpace(o.Name) != o.Name {
		return fmt.Errorf("%w: json_schema name must not have surrounding whitespace", ErrInvalidOutputFormat)
	}
	if strings.TrimSpace(o.Description) != o.Description {
		return fmt.Errorf("%w: json_schema description must not have surrounding whitespace", ErrInvalidOutputFormat)
	}
	if o.Schema.Equal(trueSchema) || o.Schema.Equal(falseSchema) {
		return fmt.Errorf("%w: json_schema schema must be an object", ErrInvalidOutputFormat)
	}
	return nil
}

func (o *OutputFormat) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := o.Validate(); err != nil {
		return err
	}
	return wirejson.Encode(encoder, (*wireOutputFormat)(o))
}

func (o *OutputFormat) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return wirejson.Admit(decoder, (*wireOutputFormat)(o), ErrInvalidOutputFormat, "chat output format", func(value *wireOutputFormat) error {
		return (*OutputFormat)(value).Validate()
	})
}

type wireOutputFormat OutputFormat

func (OutputFormat) JSONSchemaModel() any { return wireOutputFormat{} }
