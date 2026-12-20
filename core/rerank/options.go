package rerank

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/internal/ptr"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Options holds per-request reranking configuration. A positive TopK caps the
// number of results, so a request with fewer documents returns every one. A
// nil TopK inherits the configured default; without a default, every document
// is returned. A pointer to zero explicitly requests every document.
// Provider-specific controls remain in Extensions.
type Options struct {
	Model      string              `json:"model,omitzero"`
	TopK       *int                `json:"top_k,omitzero"`
	Extensions metadata.Extensions `json:"extensions,omitzero"`
}

func (o Options) Clone() Options {
	o.TopK = ptr.Clone(o.TopK)
	o.Extensions = o.Extensions.Clone()
	return o
}

func (o Options) Resolve(override Options) (Options, error) {
	o.Model = cmp.Or(override.Model, o.Model)
	o.TopK = cmp.Or(override.TopK, o.TopK)
	effective := o.Clone()
	effective.Extensions.Merge(override.Extensions)
	if err := effective.Validate(); err != nil {
		return Options{}, fmt.Errorf("rerank: resolve options: %w", err)
	}
	if err := modelid.RequireResolved(effective.Model); err != nil {
		return Options{}, fmt.Errorf("rerank: resolve options: %w: %w", ErrInvalidOptions, err)
	}
	return effective, nil
}

func (o Options) Validate() error {
	if err := modelid.Validate(o.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOptions, err)
	}
	if o.TopK != nil && *o.TopK < 0 {
		return fmt.Errorf("%w: top K must not be negative", ErrInvalidOptions)
	}
	return nil
}

// ResultLimit is the exact number of results a response ranking documentCount
// documents holds under these options.
func (o Options) ResultLimit(documentCount int) int {
	if o.TopK == nil || *o.TopK == 0 {
		return documentCount
	}
	return min(*o.TopK, documentCount)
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

type wireOptions Options

func (Options) JSONSchemaModel() any { return wireOptions{} }
