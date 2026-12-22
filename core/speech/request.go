package speech

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"math"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Options holds provider-neutral text-to-speech configuration.
// [Request.Resolve] overlays only explicitly supplied values, merges namespaced extensions, and never
// aliases mutable data from either input.
type Options struct {
	Model string `json:"model,omitzero"`

	// Voice is a provider-specific speaker profile.
	Voice string `json:"voice,omitzero"`

	// OutputFormat selects the audio encoding in the provider's vocabulary
	// ("mp3", "wav", ...); empty selects the provider default. Output.MIME
	// states the encoding the provider produced.
	OutputFormat string `json:"output_format,omitzero"`

	// Speed scales the playback rate: 1.0 is normal and zero leaves the
	// provider default.
	Speed float64 `json:"speed,omitzero"`

	Extensions metadata.Extensions `json:"extensions,omitzero"`
}

func (o Options) Validate() error {
	if !utf8.ValidString(o.Voice) || !utf8.ValidString(o.OutputFormat) {
		return fmt.Errorf("%w: voice and output format must be valid UTF-8", ErrInvalidOptions)
	}
	if err := modelid.Validate(o.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOptions, err)
	}
	if math.IsNaN(o.Speed) || math.IsInf(o.Speed, 0) || o.Speed < 0 {
		return fmt.Errorf("%w: speed must be finite and non-negative", ErrInvalidOptions)
	}
	return nil
}

func (o Options) Clone() Options {
	o.Extensions = o.Extensions.Clone()
	return o
}

func (o Options) resolve(override Options) (Options, error) {
	o.Model = cmp.Or(override.Model, o.Model)
	o.Voice = cmp.Or(override.Voice, o.Voice)
	o.OutputFormat = cmp.Or(override.OutputFormat, o.OutputFormat)
	if override.Speed != 0 {
		o.Speed = override.Speed
	}
	effective := o.Clone()
	effective.Extensions.Merge(override.Extensions)
	if err := effective.Validate(); err != nil {
		return Options{}, fmt.Errorf("speech: resolve options: %w", err)
	}
	if err := modelid.RequireResolved(effective.Model); err != nil {
		return Options{}, fmt.Errorf("speech: resolve options: %w: %w", ErrInvalidOptions, err)
	}
	return effective, nil
}

func (o *Options) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := o.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireOptions)(o))
}

func (o *Options) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireOptions)(o), ErrInvalidOptions, "options", func(candidate *wireOptions) error {
		return (*Options)(candidate).Validate()
	})
}

type Request struct {
	Text string `json:"text"`

	Options Options `json:"options,omitzero"`
}

func NewRequest(text string) (*Request, error) {
	r := &Request{Text: text}
	if err := r.Validate(); err != nil {
		return nil, fmt.Errorf("speech: create request: %w", err)
	}
	return r, nil
}

func (r *Request) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil request", ErrInvalidRequest)
	}
	if !utf8.ValidString(r.Text) {
		return fmt.Errorf("%w: text must be valid UTF-8", ErrInvalidRequest)
	}
	if r.Text == "" {
		return fmt.Errorf("%w: text must not be empty", ErrInvalidRequest)
	}
	if err := r.Options.Validate(); err != nil {
		return fmt.Errorf("%w: options: %w", ErrInvalidRequest, err)
	}
	return nil
}

// Resolve admits r and returns the request a model serves: r with its options
// laid over defaults. A provider maps the result without validating it again.
// The result shares r's input and owns its options; r is unchanged.
func (r *Request) Resolve(defaults Options) (*Request, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	options, err := defaults.resolve(r.Options)
	if err != nil {
		return nil, err
	}
	resolved := *r
	resolved.Options = options
	return &resolved, nil
}

func (r *Request) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireRequest)(r))
}

func (r *Request) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireRequest)(r), ErrInvalidRequest, "request", func(candidate *wireRequest) error {
		return (*Request)(candidate).Validate()
	})
}

type wireOptions Options

func (Options) JSONSchemaModel() any { return wireOptions{} }

type wireRequest Request

func (Request) JSONSchemaModel() any { return wireRequest{} }
