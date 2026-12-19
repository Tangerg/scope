package decision

import (
	"encoding/json/jsontext"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

type Request struct {
	Input     jsontext.Value `json:"input"`
	Questions []Question     `json:"questions"`
	Options   Options        `json:"options,omitzero"`
}

// NewRequest snapshots the input and questions so answers refer to the rubric
// and choices submitted by the caller.
func NewRequest(input jsontext.Value, questions []Question) (*Request, error) {
	request := (&Request{Input: input, Questions: questions}).Clone()
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("decision: create request: %w", err)
	}
	return request, nil
}

func (r *Request) Clone() *Request {
	if r == nil {
		return nil
	}
	clone := &Request{Input: r.Input.Clone(), Questions: make([]Question, len(r.Questions)), Options: r.Options}
	for index, question := range r.Questions {
		clone.Questions[index] = question.Clone()
	}
	return clone
}

func (r *Request) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil request", ErrInvalidRequest)
	}
	switch r.Input.Kind() {
	case jsontext.KindString, jsontext.KindBeginObject, jsontext.KindBeginArray:
		if !r.Input.IsValid() {
			return fmt.Errorf("%w: input must be a valid JSON value", ErrInvalidRequest)
		}
	default:
		return fmt.Errorf("%w: input must be a JSON string, object, or array", ErrInvalidRequest)
	}
	if len(r.Questions) == 0 {
		return fmt.Errorf("%w: at least one question is required", ErrInvalidRequest)
	}
	names := make(map[string]struct{}, len(r.Questions))
	for i, question := range r.Questions {
		if err := question.Validate(); err != nil {
			return fmt.Errorf("questions[%d]: %w", i, err)
		}
		if _, duplicate := names[question.Name]; duplicate {
			return fmt.Errorf("%w: duplicate question name %q", ErrInvalidRequest, question.Name)
		}
		names[question.Name] = struct{}{}
	}
	if err := r.Options.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return nil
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

func validName(name string) bool {
	return name != "" && utf8.ValidString(name) && strings.TrimSpace(name) == name
}

func exactlyOne(variants ...bool) bool {
	found := false
	for _, present := range variants {
		if present && found {
			return false
		}
		found = found || present
	}
	return found
}
