package decision

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

type Options struct {
	// Model overrides the provider's configured default when supplied.
	Model string `json:"model,omitzero"`
}

func (o Options) resolve(override Options) (Options, error) {
	o.Model = cmp.Or(override.Model, o.Model)
	if err := o.Validate(); err != nil {
		return Options{}, err
	}
	if err := modelid.RequireResolved(o.Model); err != nil {
		return Options{}, fmt.Errorf("%w: %w", ErrInvalidOptions, err)
	}
	return o, nil
}

func (o Options) Validate() error {
	if err := modelid.Validate(o.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOptions, err)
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
		return Options(*candidate).Validate()
	})
}

type wireOptions Options

func (Options) JSONSchemaModel() any { return wireOptions{} }
