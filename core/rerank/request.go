package rerank

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Request is one reranking call. Result indices address Documents in this
// immutable order.
type Request struct {
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	Options   Options  `json:"options,omitzero"`
}

// NewRequest snapshots documents so result indices keep addressing the original inputs.
func NewRequest(query string, documents []string) (*Request, error) {
	request := &Request{Query: query, Documents: slices.Clone(documents)}
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("rerank: create request: %w", err)
	}
	return request, nil
}

// Clone keeps the submitted request independent of the model's working copy.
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

type wireRequest Request

func (Request) JSONSchemaModel() any { return wireRequest{} }
