package chat

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/internal/modelid"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/timestamp"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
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
	if err := r.validateFields(); err != nil {
		return err
	}
	if r.Usage != nil {
		if err := r.Usage.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidResponse, err)
		}
	}
	return nil
}

func (r *ResponseMetadata) validateFields() error {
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
	r.Extra.Merge(src.Extra)
}

func (r ResponseMetadata) clone() *ResponseMetadata {
	clone := r
	if r.Usage != nil {
		clone.Usage = new(r.Usage.Clone())
	}
	clone.Extra = r.Extra.Clone()
	return &clone
}

func (r *ResponseMetadata) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.validateFields(); err != nil {
		return err
	}
	return encode(encoder, (*wireResponseMetadata)(r), ErrInvalidResponse)
}

func (r *ResponseMetadata) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireResponseMetadata)(r), ErrInvalidResponse, "response metadata", func(candidate *wireResponseMetadata) error {
		return (*ResponseMetadata)(candidate).validateFields()
	})
}

// Response is one complete generation. A finish reason is required even when
// the provider completed without a portable assistant message.
type Response struct {
	Message      *Message          `json:"message,omitzero"`
	FinishReason FinishReason      `json:"finish_reason"`
	Metadata     *ResponseMetadata `json:"metadata,omitzero"`
}

// NewResponse validates the generation and borrows its message and metadata.
// Use Clone for an independent snapshot.
func NewResponse(message *Message, finishReason FinishReason, responseMetadata *ResponseMetadata) (*Response, error) {
	response := &Response{Message: message, FinishReason: finishReason, Metadata: responseMetadata}
	if err := response.Validate(); err != nil {
		return nil, fmt.Errorf("chat: create response: %w", err)
	}
	return response, nil
}

func (r *Response) Clone() *Response {
	if r == nil {
		return nil
	}
	clone := *r
	if r.Message != nil {
		clone.Message = new(r.Message.Clone())
	}
	if r.Metadata != nil {
		clone.Metadata = r.Metadata.clone()
	}
	return &clone
}

func (r *Response) Text() string {
	if r == nil {
		return ""
	}
	return r.Message.Text()
}

func (r *Response) Validate() error {
	if err := r.validateEnvelope(); err != nil {
		return err
	}
	if r.Message != nil {
		if err := r.Message.Validate(); err != nil {
			return fmt.Errorf("%w: message: %w", ErrInvalidResponse, err)
		}
	}
	return r.Metadata.validate()
}

func (r *Response) validateEnvelope() error {
	if r == nil {
		return fmt.Errorf("%w: nil response", ErrInvalidResponse)
	}
	if r.Message != nil && r.Message.Role != RoleAssistant {
		return fmt.Errorf("%w: message role must be %q, got %q", ErrInvalidResponse, RoleAssistant, r.Message.Role)
	}
	if !r.FinishReason.Valid() {
		return fmt.Errorf("%w: missing or unknown finish reason %q", ErrInvalidResponse, r.FinishReason)
	}
	return nil
}

func (r *Response) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.validateEnvelope(); err != nil {
		return err
	}
	return encode(encoder, (*wireResponse)(r), ErrInvalidResponse)
}

func (r *Response) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireResponse)(r), ErrInvalidResponse, "response", func(candidate *wireResponse) error {
		return (*Response)(candidate).validateEnvelope()
	})
}

type wireResponseMetadata ResponseMetadata

func (ResponseMetadata) JSONSchemaModel() any { return wireResponseMetadata{} }

type wireResponse Response

func (Response) JSONSchemaModel() any { return wireResponse{} }
