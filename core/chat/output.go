package chat

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// FinishReason explains why generation stopped. Complete outputs require a
// non-empty value; ResponseDelta uses the empty value before termination.
type FinishReason string

// Adapters classify the outcome using these reasons and preserve the
// provider's own reason in ResponseMetadata.NativeFinishReason.
const (
	// FinishReasonStop means the model reached a natural stop condition,
	// including one of the caller's stop sequences. The output is complete.
	FinishReasonStop FinishReason = "stop"
	// FinishReasonLength means incomplete output that the caller may continue,
	// including token limits and provider pauses requiring another request.
	FinishReasonLength    FinishReason = "length"
	FinishReasonToolCalls FinishReason = "tool_calls"
	// FinishReasonContentFilter means provider policy withheld or cut short
	// generated content; FinishReasonRefusal means the model declined the request.
	FinishReasonContentFilter FinishReason = "content_filter"
	FinishReasonRefusal       FinishReason = "refusal"
	// FinishReasonOther is a terminal outcome without a portable match, such as
	// a malformed tool call. It must not hide truncation or policy stops.
	FinishReasonOther FinishReason = "other"
)

func (FinishReason) JSONSchemaEnum() []string {
	return []string{
		string(FinishReasonStop),
		string(FinishReasonLength),
		string(FinishReasonToolCalls),
		string(FinishReasonContentFilter),
		string(FinishReasonRefusal),
		string(FinishReasonOther),
	}
}

func (f FinishReason) String() string { return string(f) }

func (f FinishReason) Valid() bool { return slices.Contains(f.JSONSchemaEnum(), string(f)) }

// Output is the complete single provider generation produced by a chat call.
// Message may be nil when the provider completed without a portable content
// item, but FinishReason is always present.
type Output struct {
	Message      *Message     `json:"message,omitzero"`
	FinishReason FinishReason `json:"finish_reason"`
}

func NewOutput(message *Message, finishReason FinishReason) (*Output, error) {
	output := &Output{Message: message, FinishReason: finishReason}
	if err := output.Validate(); err != nil {
		return nil, fmt.Errorf("chat: create output: %w", err)
	}
	return output, nil
}

func (o *Output) Text() string {
	if o == nil || o.Message == nil {
		return ""
	}
	return o.Message.Text()
}

func (o *Output) Validate() error {
	if o == nil {
		return fmt.Errorf("%w: output must not be nil", ErrInvalidResponse)
	}
	if o.Message != nil {
		if err := o.Message.Validate(); err != nil {
			return fmt.Errorf("%w: message: %w", ErrInvalidResponse, err)
		}
		if o.Message.Role != RoleAssistant {
			return fmt.Errorf("%w: message role must be %q, got %q", ErrInvalidResponse, RoleAssistant, o.Message.Role)
		}
	}
	if !o.FinishReason.Valid() {
		return fmt.Errorf("%w: missing or unknown finish reason %q", ErrInvalidResponse, o.FinishReason)
	}
	return nil
}

func (o Output) clone() *Output {
	clone := o
	if o.Message != nil {
		clone.Message = new(o.Message.Clone())
	}
	return &clone
}

func (o *Output) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := o.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireOutput)(o))
}

func (o *Output) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireOutput)(o), ErrInvalidResponse, "output", func(candidate *wireOutput) error {
		return (*Output)(candidate).Validate()
	})
}

type wireOutput Output

func (Output) JSONSchemaModel() any { return wireOutput{} }
