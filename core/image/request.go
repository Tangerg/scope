package image

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/internal/ptr"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Options holds per-request configuration for an image-generation call.
// Pointer fields preserve the distinction between an override and a provider
// default. [Request.Resolve] snapshots mutable values and overlays only fields explicitly
// supplied by the request.
type Options struct {
	Model string `json:"model,omitzero"`

	NegativePrompt string `json:"negative_prompt,omitzero"`

	// Width and Height are in pixels.
	Width  *int64 `json:"width,omitzero"`
	Height *int64 `json:"height,omitzero"`

	Seed *int64 `json:"seed,omitzero"`

	// OutputFormat is a canonical image MIME type; empty leaves it to the provider.
	OutputFormat media.Type `json:"output_format,omitempty"`

	Extensions metadata.Extensions `json:"extensions,omitzero"`
}

func (o Options) Clone() Options {
	o.Width = ptr.Clone(o.Width)
	o.Height = ptr.Clone(o.Height)
	o.Seed = ptr.Clone(o.Seed)
	o.Extensions = o.Extensions.Clone()
	return o
}

func (o Options) resolve(override Options) (Options, error) {
	o.Model = cmp.Or(override.Model, o.Model)
	o.NegativePrompt = cmp.Or(override.NegativePrompt, o.NegativePrompt)
	o.Width = cmp.Or(override.Width, o.Width)
	o.Height = cmp.Or(override.Height, o.Height)
	o.Seed = cmp.Or(override.Seed, o.Seed)
	o.OutputFormat = cmp.Or(override.OutputFormat, o.OutputFormat)
	effective := o.Clone()
	effective.Extensions.Merge(override.Extensions)
	if err := effective.Validate(); err != nil {
		return Options{}, fmt.Errorf("image: resolve options: %w", err)
	}
	if err := modelid.RequireResolved(effective.Model); err != nil {
		return Options{}, fmt.Errorf("image: resolve options: %w: %w", ErrInvalidOptions, err)
	}
	return effective, nil
}

func (o Options) validateOutputFormat() error {
	if o.OutputFormat == "" {
		return nil
	}
	mediaType, err := media.ParseType(string(o.OutputFormat))
	if err != nil {
		return fmt.Errorf("invalid output format: %w", err)
	}
	if mediaType.TopLevel() != media.TopLevelImage {
		return fmt.Errorf("output format %q is not an image MIME type", o.OutputFormat)
	}
	if mediaType != o.OutputFormat {
		return fmt.Errorf("output format must be the canonical MIME form %q without parameters", mediaType)
	}
	return nil
}

func (o Options) Validate() error {
	if !utf8.ValidString(o.NegativePrompt) {
		return fmt.Errorf("%w: negative prompt must be valid UTF-8", ErrInvalidOptions)
	}
	if err := modelid.Validate(o.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOptions, err)
	}
	if o.Width != nil && *o.Width <= 0 {
		return fmt.Errorf("%w: width must be positive", ErrInvalidOptions)
	}
	if o.Height != nil && *o.Height <= 0 {
		return fmt.Errorf("%w: height must be positive", ErrInvalidOptions)
	}
	if o.Seed != nil && *o.Seed < 0 {
		return fmt.Errorf("%w: seed must not be negative", ErrInvalidOptions)
	}
	if err := o.validateOutputFormat(); err != nil {
		return fmt.Errorf("%w: output format: %w", ErrInvalidOptions, err)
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
	return jsoncodec.Admit(decoder, (*wireOptions)(o), ErrInvalidOptions, "options", func(candidate *wireOptions) error {
		return (*Options)(candidate).Validate()
	})
}

type Request struct {
	Prompt string `json:"prompt"`

	Options Options `json:"options,omitzero"`
}

func NewRequest(prompt string) (*Request, error) {
	r := &Request{Prompt: prompt}
	if err := r.Validate(); err != nil {
		return nil, fmt.Errorf("image: create request: %w", err)
	}
	return r, nil
}

func (r *Request) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil request", ErrInvalidRequest)
	}
	if !utf8.ValidString(r.Prompt) {
		return fmt.Errorf("%w: prompt must be valid UTF-8", ErrInvalidRequest)
	}
	if r.Prompt == "" {
		return fmt.Errorf("%w: prompt must not be empty", ErrInvalidRequest)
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
