package chat

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/internal/wirejson"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/timestamp"
)

var ErrInvalidResponse = errors.New("chat: invalid response")

type ResponseMetadata struct {
	ID    string `json:"id,omitempty"`
	Model string `json:"model,omitempty"`
	// NativeFinishReason is the provider's own terminal reason that the
	// portable FinishReason classifies, so the distinctions a classification
	// erases stay readable without knowing each provider's vocabulary.
	NativeFinishReason string `json:"native_finish_reason,omitempty"`
	// Usage is nil when token accounting was not reported. A non-nil zero
	// value records an explicitly reported zero total.
	Usage     *Usage       `json:"usage,omitzero"`
	CreatedAt time.Time    `json:"created_at,omitzero"`
	Extra     metadata.Map `json:"extra,omitzero"`
}

func (r *ResponseMetadata) validate() error {
	if r == nil {
		return nil
	}
	if err := modelid.Validate(r.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidResponse, err)
	}
	if !utf8.ValidString(r.ID) {
		return fmt.Errorf("%w: response metadata ID must be valid UTF-8", ErrInvalidResponse)
	}
	if err := timestamp.Validate(r.CreatedAt); err != nil {
		return fmt.Errorf("%w: response metadata created_at: %w", ErrInvalidResponse, err)
	}
	if r.ID != "" && strings.TrimSpace(r.ID) != r.ID {
		return fmt.Errorf("%w: response metadata ID must not have surrounding whitespace", ErrInvalidResponse)
	}
	if !utf8.ValidString(r.NativeFinishReason) || strings.TrimSpace(r.NativeFinishReason) != r.NativeFinishReason {
		return fmt.Errorf("%w: native finish reason must be trimmed UTF-8", ErrInvalidResponse)
	}
	if r.Usage != nil {
		if err := r.Usage.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidResponse, err)
		}
	}
	if err := r.Extra.Validate(); err != nil {
		return fmt.Errorf("%w: response metadata: %w", ErrInvalidResponse, err)
	}
	return nil
}

func (r *ResponseMetadata) mergeValidated(src ResponseMetadata) {
	if src.ID != "" {
		r.ID = src.ID
	}
	if src.Model != "" {
		r.Model = src.Model
	}
	if src.NativeFinishReason != "" {
		r.NativeFinishReason = src.NativeFinishReason
	}
	if src.Usage != nil {
		r.Usage = new(src.Usage.Clone())
	}
	if !src.CreatedAt.IsZero() {
		r.CreatedAt = src.CreatedAt
	}
	mergeValidatedMetadata(&r.Extra, src.Extra)
}

func (r ResponseMetadata) clone() *ResponseMetadata {
	clone := r
	if r.Usage != nil {
		clone.Usage = new(r.Usage.Clone())
	}
	clone.Extra = r.Extra.Clone()
	return &clone
}

func (r ResponseMetadata) MarshalJSON() ([]byte, error) {
	if err := (&r).validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(wireResponseMetadata(r), jsonv2.Deterministic(true))
}

func (r *ResponseMetadata) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireResponseMetadata)(r), ErrInvalidResponse, "response metadata", func(candidate *wireResponseMetadata) error {
		return (*ResponseMetadata)(candidate).validate()
	})
}

type Response struct {
	Output   *Output           `json:"output,omitzero"`
	Metadata *ResponseMetadata `json:"metadata,omitzero"`
}

func NewResponse(output *Output, responseMetadata *ResponseMetadata) (*Response, error) {
	response := &Response{Output: output, Metadata: responseMetadata}
	if err := response.Validate(); err != nil {
		return nil, fmt.Errorf("chat: create response: %w", err)
	}
	return response, nil
}

func (r *Response) Clone() *Response {
	if r == nil {
		return nil
	}
	clone := &Response{}
	if r.Output != nil {
		clone.Output = r.Output.clone()
	}
	if r.Metadata != nil {
		clone.Metadata = r.Metadata.clone()
	}
	return clone
}

func (r *Response) Text() string {
	if r == nil {
		return ""
	}
	return r.Output.Text()
}

func (r *Response) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil response", ErrInvalidResponse)
	}
	if r.Output == nil {
		return fmt.Errorf("%w: output must not be nil", ErrInvalidResponse)
	}
	if err := r.Output.Validate(); err != nil {
		return fmt.Errorf("%w: output: %w", ErrInvalidResponse, err)
	}
	if err := r.Metadata.validate(); err != nil {
		return fmt.Errorf("%w: metadata: %w", ErrInvalidResponse, err)
	}
	return nil
}

func (r Response) MarshalJSON() ([]byte, error) {
	if err := (&r).Validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(wireResponse(r), jsonv2.Deterministic(true))
}

func (r *Response) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireResponse)(r), ErrInvalidResponse, "response", func(candidate *wireResponse) error {
		return (*Response)(candidate).Validate()
	})
}

type wireResponseMetadata ResponseMetadata

func (ResponseMetadata) JSONSchemaModel() any { return wireResponseMetadata{} }

type wireResponse Response

func (Response) JSONSchemaModel() any { return wireResponse{} }
