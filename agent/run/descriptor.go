package run

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// rejectEverySchema is the JSON Schema no value satisfies; a Definition that
// declares no Signal schema accepts no unaddressed input.
var rejectEverySchema = jsonschema.MustParse([]byte("false"))

const MaxDescriptionBytes = 4096

func ValidDescription(description string) bool {
	return validBoundedText(description, MaxDescriptionBytes)
}

var ErrInvalidDescriptor = errors.New("run: invalid descriptor")

// DescriptorConfig contains the complete static contract of a Definition.
// Executable implementation and frozen configuration identity belong to a
// Program, not this contract.
type DescriptorConfig struct {
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	InputSchema  jsonschema.Schema `json:"input_schema"`
	OutputSchema jsonschema.Schema `json:"output_schema"`

	// SignalSchema declares unaddressed Host input. The zero value rejects all
	// unaddressed Signals. Addressed replies belong to their external wait;
	// Runtime-owned protocol frames never pass through this schema.
	SignalSchema jsonschema.Schema `json:"signal_schema"`
}

func (d DescriptorConfig) freeze() (Descriptor, error) {
	if !QualifiedName(d.Name).Valid() {
		return Descriptor{}, fmt.Errorf("%w: name must start with a lowercase letter and contain only lowercase letters, digits, '.', '_' or '-'", ErrInvalidDescriptor)
	}
	if !ValidDescription(d.Description) {
		return Descriptor{}, fmt.Errorf("%w: description must be non-empty, trimmed UTF-8, and at most %d bytes", ErrInvalidDescriptor, MaxDescriptionBytes)
	}
	if !d.InputSchema.Valid() {
		return Descriptor{}, fmt.Errorf("%w: input schema: %w", ErrInvalidDescriptor, jsonschema.ErrInvalid)
	}
	if !d.OutputSchema.Valid() {
		return Descriptor{}, fmt.Errorf("%w: output schema: %w", ErrInvalidDescriptor, jsonschema.ErrInvalid)
	}
	if !d.SignalSchema.Valid() {
		return Descriptor{}, fmt.Errorf("%w: signal schema: %w", ErrInvalidDescriptor, jsonschema.ErrInvalid)
	}
	digest, err := digestJSON(d)
	if err != nil {
		return Descriptor{}, fmt.Errorf("%w: digest: %w", ErrInvalidDescriptor, err)
	}
	return Descriptor{contract: d, digest: digest}, nil
}

// Descriptor is an immutable Definition contract. It contains no executable
// behavior or Program configuration.
type Descriptor struct {
	contract DescriptorConfig
	digest   Digest
}

// NewDescriptor supplies the default only for a local declaration. A persisted
// descriptor must carry the exact signal policy its digest was computed from.
func NewDescriptor(config DescriptorConfig) (Descriptor, error) {
	if !config.SignalSchema.Valid() {
		config.SignalSchema = rejectEverySchema
	}
	return config.freeze()
}

func (d Descriptor) Name() string { return d.contract.Name }

func (d Descriptor) Description() string { return d.contract.Description }

func (d Descriptor) InputSchema() jsonschema.Schema { return d.contract.InputSchema }

func (d Descriptor) OutputSchema() jsonschema.Schema { return d.contract.OutputSchema }

// SignalSchema returns the unaddressed input contract; false rejects all input.
func (d Descriptor) SignalSchema() jsonschema.Schema { return d.contract.SignalSchema }

func (d Descriptor) Digest() Digest { return d.digest }

func (d Descriptor) Valid() bool { return d.digest.Valid() }

// AdmitInput returns input checked against this program's input contract.
func (d Descriptor) AdmitInput(input Payload) (Payload, error) {
	return d.admit(input, d.contract.InputSchema)
}

// AdmitOutput returns output checked against this program's result contract.
func (d Descriptor) AdmitOutput(output Payload) (Payload, error) {
	return d.admit(output, d.contract.OutputSchema)
}

func (d Descriptor) admit(value Payload, schema jsonschema.Schema) (Payload, error) {
	if !d.Valid() {
		return Payload{}, ErrInvalidDescriptor
	}
	checked, err := value.CheckedAgainst(schema)
	if err != nil {
		return Payload{}, fmt.Errorf("%w: schema validation: %w", ErrInvalidPayload, err)
	}
	return checked, nil
}

// AdmitSignal checks unaddressed input. Addressed answers use [Wait.AdmitAnswer].
func (d Descriptor) AdmitSignal(input Payload) (Payload, error) {
	if !d.Valid() {
		return Payload{}, ErrInvalidDescriptor
	}
	checked, err := input.CheckedAgainst(d.contract.SignalSchema)
	if err != nil {
		return Payload{}, fmt.Errorf("%w: unaddressed input: %w", ErrSignalRejected, err)
	}
	return checked, nil
}

func (d Descriptor) EncodeInput[T any](value T) (Payload, error) {
	if !d.Valid() {
		return Payload{}, ErrInvalidDescriptor
	}
	input, err := EncodePayload(value)
	if err != nil {
		return Payload{}, err
	}
	return d.AdmitInput(input)
}

func (d Descriptor) DecodeOutput[T any](output Payload) (T, error) {
	checked, err := d.AdmitOutput(output)
	if err != nil {
		var zero T
		return zero, err
	}
	return checked.Decode[T]()
}

func (d *Descriptor) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !d.Valid() {
		return ErrInvalidDescriptor
	}
	return jsoncodec.Encode(encoder, &d.contract)
}

func (d *Descriptor) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	contract, err := jsoncodec.Decode[DescriptorConfig](decoder)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidDescriptor, err)
	}
	value, err := contract.freeze()
	if err != nil {
		return err
	}
	*d = value
	return nil
}

func (Descriptor) JSONSchemaModel() any { return DescriptorConfig{} }
