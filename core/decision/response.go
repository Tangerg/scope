package decision

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/internal/tokencount"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Response contains answers in the order of the corresponding questions.
type Response struct {
	Answers  []Answer          `json:"answers"`
	Metadata *ResponseMetadata `json:"metadata,omitzero"`
}

func NewResponse(answers []Answer, responseMetadata *ResponseMetadata) (*Response, error) {
	response := &Response{Answers: slices.Clone(answers), Metadata: responseMetadata}
	if err := response.Validate(); err != nil {
		return nil, fmt.Errorf("decision: create response: %w", err)
	}
	return response, nil
}

func (r *Response) Validate() error {
	if r == nil || len(r.Answers) == 0 {
		return fmt.Errorf("%w: at least one answer is required", ErrInvalidResponse)
	}
	names := make(map[string]struct{}, len(r.Answers))
	for i, answer := range r.Answers {
		if err := answer.Validate(); err != nil {
			return fmt.Errorf("answers[%d]: %w", i, err)
		}
		if _, duplicate := names[answer.Name]; duplicate {
			return fmt.Errorf("%w: duplicate answer name %q", ErrInvalidResponse, answer.Name)
		}
		names[answer.Name] = struct{}{}
	}
	return r.Metadata.validate()
}

func (r *Response) ValidateFor(request Request) error {
	if err := request.Validate(); err != nil {
		return err
	}
	if r == nil {
		return fmt.Errorf("%w: nil response", ErrInvalidResponse)
	}
	if len(r.Answers) != request.QuestionCount() {
		return fmt.Errorf("%w: got %d answers for %d questions", ErrInvalidResponse, len(r.Answers), request.QuestionCount())
	}
	// The request already owns a unique, valid name at each position.
	for i, answer := range r.Answers {
		if err := answer.validateFor(request.questions[i]); err != nil {
			return fmt.Errorf("answers[%d]: %w", i, err)
		}
	}
	return r.Metadata.validate()
}

func (r *Response) First() *Answer {
	if r == nil || len(r.Answers) == 0 {
		return nil
	}
	return &r.Answers[0]
}

func (r *Response) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireResponse)(r))
}

func (r *Response) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireResponse)(r), ErrInvalidResponse, "response", func(candidate *wireResponse) error {
		return (*Response)(candidate).Validate()
	})
}

type wireResponse Response

func (Response) JSONSchemaModel() any { return wireResponse{} }

type ResponseMetadata struct {
	ID    string       `json:"id,omitzero"`
	Model string       `json:"model,omitzero"`
	Usage *Usage       `json:"usage,omitzero"`
	Extra metadata.Map `json:"extra,omitzero"`
}

func (r *ResponseMetadata) validate() error {
	if r == nil {
		return nil
	}
	if err := modelid.Validate(r.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidResponse, err)
	}
	if err := modelid.Validate(r.ID); err != nil {
		return fmt.Errorf("%w: response id: %w", ErrInvalidResponse, err)
	}
	if r.Usage != nil {
		if err := r.Usage.validate(); err != nil {
			return err
		}
	}
	return nil
}

func (r *ResponseMetadata) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireResponseMetadata)(r))
}

func (r *ResponseMetadata) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireResponseMetadata)(r), ErrInvalidResponse, "response metadata", func(candidate *wireResponseMetadata) error {
		return (*ResponseMetadata)(candidate).validate()
	})
}

type wireResponseMetadata ResponseMetadata

func (ResponseMetadata) JSONSchemaModel() any { return wireResponseMetadata{} }

// Usage contains only token counts the provider reported. Nil counts are unknown.
type Usage struct {
	InputTokens  *int64 `json:"input_tokens,omitzero"`
	OutputTokens *int64 `json:"output_tokens,omitzero"`
}

func (u Usage) validate() error {
	if u.InputTokens == nil && u.OutputTokens == nil {
		return fmt.Errorf("%w: usage requires a reported token count", ErrInvalidResponse)
	}
	if err := tokencount.Validate(u.InputTokens, u.OutputTokens); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidResponse, err)
	}
	return nil
}

func (u *Usage) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := u.validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireUsage)(u))
}

func (u *Usage) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireUsage)(u), ErrInvalidResponse, "usage", func(candidate *wireUsage) error {
		return Usage(*candidate).validate()
	})
}

type wireUsage Usage

func (Usage) JSONSchemaModel() any { return wireUsage{} }
