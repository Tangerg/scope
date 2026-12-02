package embedding

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/internal/ptr"
	"github.com/Tangerg/scope/core/internal/wirejson"
	"github.com/Tangerg/scope/core/metadata"
)

// Options holds per-request configuration for an embedding call. Pointer
// fields use nil to preserve the distinction between an override and a provider
// default. Resolve snapshots mutable values and overlays only fields explicitly
// supplied by the request.
type Options struct {
	Model string `json:"model"`

	Dimensions *int64 `json:"dimensions,omitzero"`

	Extensions metadata.Extensions `json:"extensions,omitzero"`
}

func (o Options) Clone() Options {
	return Options{
		Model:      o.Model,
		Dimensions: ptr.Clone(o.Dimensions),
		Extensions: o.Extensions.Clone(),
	}
}

func (o Options) Resolve(override Options) (Options, error) {
	effective := o.Clone()
	if err := effective.applyOverride(override); err != nil {
		return Options{}, fmt.Errorf("embedding: resolve options: %w: %w", ErrInvalidOptions, err)
	}
	if err := effective.Validate(); err != nil {
		return Options{}, fmt.Errorf("embedding: resolve options: %w", err)
	}
	if err := modelid.RequireResolved(effective.Model); err != nil {
		return Options{}, fmt.Errorf("embedding: resolve options: %w: %w", ErrInvalidOptions, err)
	}
	return effective, nil
}

func (o *Options) applyOverride(override Options) error {
	if override.Model != "" {
		o.Model = override.Model
	}
	if override.Dimensions != nil {
		o.Dimensions = ptr.Clone(override.Dimensions)
	}
	if !override.Extensions.IsZero() {
		if err := o.Extensions.Merge(override.Extensions); err != nil {
			return fmt.Errorf("merge extensions: %w", err)
		}
	}
	return nil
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

func (o Options) MarshalJSON() ([]byte, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(wireOptions(o))
}

func (o *Options) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireOptions)(o), ErrInvalidOptions, "options", func(candidate *wireOptions) error {
		return (*Options)(candidate).Validate()
	})
}

type Request struct {
	Texts []string `json:"texts,omitzero"`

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

func (r Request) MarshalJSON() ([]byte, error) {
	if err := (&r).Validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(wireRequest(r))
}

func (r *Request) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireRequest)(r), ErrInvalidRequest, "request", func(candidate *wireRequest) error {
		return (*Request)(candidate).Validate()
	})
}

type wireOptions Options

func (Options) JSONSchemaModel() any { return wireOptions{} }

type wireRequest Request

func (Request) JSONSchemaModel() any { return wireRequest{} }
