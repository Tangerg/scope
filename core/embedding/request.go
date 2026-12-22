package embedding

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/internal/ptr"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Options holds per-request configuration for an embedding call. Pointer
// fields use nil to preserve the distinction between an override and a provider
// default. [Request.Resolve] snapshots mutable values and overlays only fields explicitly
// supplied by the request.
type Options struct {
	Model string `json:"model,omitzero"`

	Dimensions *int64 `json:"dimensions,omitzero" jsonschema:"minimum=1"`

	Extensions metadata.Extensions `json:"extensions,omitzero"`
}

func (o Options) Clone() Options {
	o.Dimensions = ptr.Clone(o.Dimensions)
	o.Extensions = o.Extensions.Clone()
	return o
}

func (o Options) resolve(override Options) (Options, error) {
	o.Model = cmp.Or(override.Model, o.Model)
	o.Dimensions = cmp.Or(override.Dimensions, o.Dimensions)
	effective := o.Clone()
	effective.Extensions.Merge(override.Extensions)
	if err := effective.Validate(); err != nil {
		return Options{}, fmt.Errorf("embedding: resolve options: %w", err)
	}
	if err := modelid.RequireResolved(effective.Model); err != nil {
		return Options{}, fmt.Errorf("embedding: resolve options: %w: %w", ErrInvalidOptions, err)
	}
	return effective, nil
}

func (o Options) Validate() error {
	if err := modelid.Validate(o.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOptions, err)
	}
	if o.Dimensions != nil && *o.Dimensions <= 0 {
		return fmt.Errorf("%w: dimensions must be positive", ErrInvalidOptions)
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
	Texts []string `json:"texts" jsonschema:"minItems=1"`

	Options Options `json:"options,omitzero"`
}

// NewRequest snapshots the caller's input texts.
func NewRequest(texts []string) (*Request, error) {
	r := &Request{Texts: slices.Clone(texts)}
	if err := r.Validate(); err != nil {
		return nil, fmt.Errorf("embedding: create request: %w", err)
	}
	return r, nil
}

// Clone keeps the submitted request independent of the model's working copy.
func (r *Request) Clone() *Request {
	if r == nil {
		return nil
	}
	return &Request{Texts: slices.Clone(r.Texts), Options: r.Options.Clone()}
}

func (r *Request) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil request", ErrInvalidRequest)
	}
	if len(r.Texts) == 0 {
		return fmt.Errorf("%w: texts must contain at least one entry", ErrInvalidRequest)
	}
	for i, text := range r.Texts {
		if !utf8.ValidString(text) {
			return fmt.Errorf("%w: texts[%d] must be valid UTF-8", ErrInvalidRequest, i)
		}
		if text == "" {
			return fmt.Errorf("%w: texts[%d] must not be empty", ErrInvalidRequest, i)
		}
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
