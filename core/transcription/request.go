package transcription

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Options holds provider-neutral transcription configuration. Provider-specific
// controls belong in Extensions. [Request.Resolve] overlays only explicitly supplied
// values and snapshots extension data, leaving both inputs unchanged.
type Options struct {
	Model string `json:"model,omitzero"`

	// Language is an ISO-639-1 language code (e.g. "en", "zh") hinting
	// the spoken language. Empty leaves detection to the provider.
	Language string `json:"language,omitzero"`

	Extensions metadata.Extensions `json:"extensions,omitzero"`
}

func (o Options) Clone() Options {
	o.Extensions = o.Extensions.Clone()
	return o
}

func (o Options) resolve(override Options) (Options, error) {
	o.Model = cmp.Or(override.Model, o.Model)
	o.Language = cmp.Or(override.Language, o.Language)
	effective := o.Clone()
	effective.Extensions.Merge(override.Extensions)
	if err := effective.Validate(); err != nil {
		return Options{}, fmt.Errorf("transcription: resolve options: %w", err)
	}
	if err := modelid.RequireResolved(effective.Model); err != nil {
		return Options{}, fmt.Errorf("transcription: resolve options: %w: %w", ErrInvalidOptions, err)
	}
	return effective, nil
}

func (o Options) Validate() error {
	if !utf8.ValidString(o.Language) {
		return fmt.Errorf("%w: language must be valid UTF-8", ErrInvalidOptions)
	}
	if err := modelid.Validate(o.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOptions, err)
	}
	if o.Language != "" && strings.TrimSpace(o.Language) != o.Language {
		return fmt.Errorf("%w: language must not have surrounding whitespace", ErrInvalidOptions)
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
	Audio *media.Media `json:"audio,omitzero"`

	Options Options `json:"options,omitzero"`
}

func NewRequest(audio *media.Media) (*Request, error) {
	r := &Request{Audio: audio}
	if err := r.Validate(); err != nil {
		return nil, fmt.Errorf("transcription: create request: %w", err)
	}
	return r, nil
}

func (r *Request) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil request", ErrInvalidRequest)
	}
	if r.Audio == nil {
		return fmt.Errorf("%w: audio must not be nil", ErrInvalidRequest)
	}
	if err := r.Audio.RequireMIME(); err != nil {
		return fmt.Errorf("%w: audio: %w", ErrInvalidRequest, err)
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
