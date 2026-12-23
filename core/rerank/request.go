package rerank

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

type Request struct {
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	Options   Options  `json:"options,omitzero"`
}

// NewRequest copies documents.
func NewRequest(query string, documents []string) (*Request, error) {
	request := &Request{Query: query, Documents: slices.Clone(documents)}
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("rerank: create request: %w", err)
	}
	return request, nil
}

func (r *Request) Clone() *Request {
	if r == nil {
		return nil
	}
	return &Request{Query: r.Query, Documents: slices.Clone(r.Documents), Options: r.Options.Clone()}
}

func (r *Request) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil request", ErrInvalidRequest)
	}
	if !utf8.ValidString(r.Query) {
		return fmt.Errorf("%w: query must be valid UTF-8", ErrInvalidRequest)
	}
	if strings.TrimSpace(r.Query) == "" {
		return fmt.Errorf("%w: query must not be blank", ErrInvalidRequest)
	}
	if len(r.Documents) == 0 {
		return fmt.Errorf("%w: documents must contain at least one entry", ErrInvalidRequest)
	}
	for index, document := range r.Documents {
		if !utf8.ValidString(document) {
			return fmt.Errorf("%w: documents[%d] must be valid UTF-8", ErrInvalidRequest, index)
		}
		if strings.TrimSpace(document) == "" {
			return fmt.Errorf("%w: documents[%d] must not be blank", ErrInvalidRequest, index)
		}
	}
	if err := r.Options.Validate(); err != nil {
		return fmt.Errorf("%w: options: %w", ErrInvalidRequest, err)
	}
	return nil
}

// Resolve validates r and lays its options over defaults. The result shares r's
// input and owns its options.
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

type wireRequest Request

func (Request) JSONSchemaModel() any { return wireRequest{} }
