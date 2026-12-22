package chat

import (
	"cmp"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math"
	"slices"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/internal/ptr"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidOptions = errors.New("chat: invalid options")

const (
	minimumPenalty     = -2.0
	maximumPenalty     = 2.0
	minimumTemperature = 0.0
	maximumTemperature = 2.0
	minimumTopP        = 0.0
	maximumTopP        = 1.0
)

// Options contains per-request overrides; zero values use provider defaults.
// Adapters must report unsupported populated fields, never drop them.
type Options struct {
	Model            string              `json:"model,omitempty"`
	OutputFormat     *OutputFormat       `json:"output_format,omitzero"`
	FrequencyPenalty *float64            `json:"frequency_penalty,omitzero"`
	MaxOutputTokens  *int64              `json:"max_output_tokens,omitzero" jsonschema:"minimum=1"`
	PresencePenalty  *float64            `json:"presence_penalty,omitzero"`
	ReasoningEffort  ReasoningEffort     `json:"reasoning_effort,omitempty"`
	Stop             []string            `json:"stop,omitzero"`
	Temperature      *float64            `json:"temperature,omitzero"`
	TopK             *int64              `json:"top_k,omitzero" jsonschema:"minimum=1"`
	TopP             *float64            `json:"top_p,omitzero"`
	Extensions       metadata.Extensions `json:"extensions,omitzero"`
}

func (Options) JSONSchemaConstraints() jsonschema.Constraints {
	penalty := jsonschema.Constraints{Minimum: new(minimumPenalty), Maximum: new(maximumPenalty)}
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{
		"frequency_penalty": penalty,
		"presence_penalty":  penalty,
		"temperature":       {Minimum: new(minimumTemperature), Maximum: new(maximumTemperature)},
		"top_p":             {Minimum: new(minimumTopP), Maximum: new(maximumTopP)},
	}}
}

func (o Options) Clone() Options {
	o.OutputFormat = o.OutputFormat.Clone()
	o.FrequencyPenalty = ptr.Clone(o.FrequencyPenalty)
	o.MaxOutputTokens = ptr.Clone(o.MaxOutputTokens)
	o.PresencePenalty = ptr.Clone(o.PresencePenalty)
	o.Stop = slices.Clone(o.Stop)
	o.Temperature = ptr.Clone(o.Temperature)
	o.TopK = ptr.Clone(o.TopK)
	o.TopP = ptr.Clone(o.TopP)
	o.Extensions = o.Extensions.Clone()
	return o
}

// resolve overlays only explicitly populated override values and returns an
// independently owned, validated result that names a model. Neither input is
// mutated.
func (o Options) resolve(override Options) (Options, error) {
	o.Model = cmp.Or(override.Model, o.Model)
	o.OutputFormat = cmp.Or(override.OutputFormat, o.OutputFormat)
	o.FrequencyPenalty = cmp.Or(override.FrequencyPenalty, o.FrequencyPenalty)
	o.MaxOutputTokens = cmp.Or(override.MaxOutputTokens, o.MaxOutputTokens)
	o.PresencePenalty = cmp.Or(override.PresencePenalty, o.PresencePenalty)
	o.ReasoningEffort = cmp.Or(override.ReasoningEffort, o.ReasoningEffort)
	if override.Stop != nil {
		o.Stop = override.Stop
	}
	o.Temperature = cmp.Or(override.Temperature, o.Temperature)
	o.TopK = cmp.Or(override.TopK, o.TopK)
	o.TopP = cmp.Or(override.TopP, o.TopP)
	effective := o.Clone()
	effective.Extensions.Merge(override.Extensions)
	if err := effective.Validate(); err != nil {
		return Options{}, fmt.Errorf("chat: resolve options: %w", err)
	}
	if err := modelid.RequireResolved(effective.Model); err != nil {
		return Options{}, fmt.Errorf("chat: resolve options: %w: %w", ErrInvalidOptions, err)
	}
	return effective, nil
}

func (o Options) Validate() error {
	if err := modelid.Validate(o.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOptions, err)
	}
	if o.OutputFormat != nil {
		if err := o.OutputFormat.Validate(); err != nil {
			return fmt.Errorf("%w: output_format: %w", ErrInvalidOptions, err)
		}
	}
	if err := validateFloat("frequency_penalty", o.FrequencyPenalty, minimumPenalty, maximumPenalty); err != nil {
		return err
	}
	if err := validatePositive("max_output_tokens", o.MaxOutputTokens); err != nil {
		return err
	}
	if err := validateFloat("presence_penalty", o.PresencePenalty, minimumPenalty, maximumPenalty); err != nil {
		return err
	}
	if err := o.ReasoningEffort.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOptions, err)
	}
	for i, stop := range o.Stop {
		if !utf8.ValidString(stop) {
			return fmt.Errorf("%w: stop[%d] must be valid UTF-8", ErrInvalidOptions, i)
		}
		if stop == "" {
			return fmt.Errorf("%w: stop[%d] must not be empty", ErrInvalidOptions, i)
		}
	}
	if err := validateFloat("temperature", o.Temperature, minimumTemperature, maximumTemperature); err != nil {
		return err
	}
	if err := validatePositive("top_k", o.TopK); err != nil {
		return err
	}
	if err := validateFloat("top_p", o.TopP, minimumTopP, maximumTopP); err != nil {
		return err
	}
	return nil
}

func validatePositive(name string, value *int64) error {
	if value != nil && *value <= 0 {
		return fmt.Errorf("%w: %s must be greater than zero", ErrInvalidOptions, name)
	}
	return nil
}

func validateFloat(name string, value *float64, minValue, maxValue float64) error {
	if value == nil {
		return nil
	}
	if math.IsNaN(*value) || math.IsInf(*value, 0) || *value < minValue || *value > maxValue {
		return fmt.Errorf("%w: %s must be between %g and %g", ErrInvalidOptions, name, minValue, maxValue)
	}
	return nil
}

func (o *Options) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := o.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireOptions)(o))
}

func (o *Options) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireOptions)(o), ErrInvalidOptions, "chat options", func(value *wireOptions) error {
		return (*Options)(value).Validate()
	})
}

type wireOptions Options

func (Options) JSONSchemaModel() any { return wireOptions{} }
