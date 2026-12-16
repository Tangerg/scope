package chat

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	corecontent "github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/internal/wirejson"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema"
)

// PartDeltaKind identifies transport increments whose lifecycle differs from a
// complete Part, including incomplete tool arguments and citation attachment.
type PartDeltaKind string

const (
	PartDeltaText      PartDeltaKind = "text"
	PartDeltaMedia     PartDeltaKind = "media"
	PartDeltaReasoning PartDeltaKind = "reasoning"
	PartDeltaToolCall  PartDeltaKind = "tool_call"
	PartDeltaDiscovery PartDeltaKind = "tool_discovery"
	PartDeltaCitation  PartDeltaKind = "citation"
	PartDeltaRefusal   PartDeltaKind = "refusal"
)

var deltaKinds = PartDelta{}.JSONSchemaConstraints().Union

func (PartDeltaKind) JSONSchemaEnum() []string { return deltaKinds.Values() }

func (p PartDeltaKind) Valid() bool { return slices.Contains(p.JSONSchemaEnum(), string(p)) }

// partKind is the kind of the Part a delta builds; citations attach to text.
func (p PartDeltaKind) partKind() PartKind {
	switch p {
	case PartDeltaText, PartDeltaCitation:
		return PartText
	case PartDeltaMedia:
		return PartMedia
	case PartDeltaReasoning:
		return PartReasoning
	case PartDeltaToolCall:
		return PartToolCall
	case PartDeltaDiscovery:
		return PartDiscovery
	case PartDeltaRefusal:
		return PartRefusal
	default:
		return ""
	}
}

// PartDelta is one transport increment of the part named by Index. It is
// intentionally distinct from Part because incomplete tool arguments and
// citation attachment are not valid stable message content.
type PartDelta struct {
	// Index names one part of a response; it is an identity, not a position.
	// Every delta with the same Index builds that part, and parts take their
	// message order from their first delta. Providers forward a native block
	// index or assign one per part, so neither adjacency nor metadata decides
	// where one part ends and the next begins.
	Index          int                   `json:"index,omitzero" jsonschema:"minimum=0"`
	Kind           PartDeltaKind         `json:"kind"`
	Text           string                `json:"text,omitempty" jsonschema:"minLength=1"`
	Media          *media.Media          `json:"media,omitzero"`
	ReasoningState []byte                `json:"reasoning_state,omitempty" jsonschema:"minLength=1"`
	ToolCall       *ToolCallDelta        `json:"tool_call,omitzero"`
	Discovery      *ToolDiscoveryItem    `json:"tool_discovery,omitzero"`
	Citation       *corecontent.Citation `json:"citation,omitzero"`
	Metadata       metadata.Map          `json:"metadata,omitzero"`
}

func NewTextDelta(text string) PartDelta {
	return PartDelta{Kind: PartDeltaText, Text: text}
}

func NewMediaDelta(value *media.Media) PartDelta {
	return PartDelta{Kind: PartDeltaMedia, Media: value}
}

// NewReasoningDelta snapshots visible reasoning or opaque replay state.
func NewReasoningDelta(text string, state []byte) PartDelta {
	return PartDelta{Kind: PartDeltaReasoning, Text: text, ReasoningState: slices.Clone(state)}
}

func NewToolCallDelta(delta ToolCallDelta) PartDelta {
	return PartDelta{Kind: PartDeltaToolCall, ToolCall: new(delta)}
}

func NewToolDiscoveryDelta(item ToolDiscoveryItem) PartDelta {
	return PartDelta{Kind: PartDeltaDiscovery, Discovery: item.Clone()}
}

func NewCitationDelta(citation corecontent.Citation) PartDelta {
	return PartDelta{Kind: PartDeltaCitation, Citation: new(citation)}
}

func NewRefusalDelta(text string) PartDelta {
	return PartDelta{Kind: PartDeltaRefusal, Text: text}
}

func (p PartDelta) Clone() PartDelta {
	clone := p
	clone.Media = p.Media.Clone()
	clone.ReasoningState = slices.Clone(p.ReasoningState)
	clone.Metadata = p.Metadata.Clone()
	clone.Discovery = p.Discovery.Clone()
	if p.ToolCall != nil {
		clone.ToolCall = new(*p.ToolCall)
	}
	if p.Citation != nil {
		citation := *p.Citation
		clone.Citation = &citation
	}
	return clone
}

func (PartDelta) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Union: &jsonschema.TaggedUnion{Discriminator: "kind", Variants: []jsonschema.Variant{
		{Value: string(PartDeltaText), Required: []string{"text"}},
		{Value: string(PartDeltaMedia), Required: []string{"media"}},
		{Value: string(PartDeltaReasoning), Required: []string{"text"}, Optional: []string{"reasoning_state"}},
		{Value: string(PartDeltaReasoning), Required: []string{"reasoning_state"}, Optional: []string{"text"}},
		{Value: string(PartDeltaToolCall), Required: []string{"tool_call"}},
		{Value: string(PartDeltaDiscovery), Required: []string{"tool_discovery"}},
		{Value: string(PartDeltaCitation), Required: []string{"citation"}},
		{Value: string(PartDeltaRefusal), Required: []string{"text"}},
	}}}
}

func (p PartDelta) Validate() error {
	if p.Index < 0 {
		return fmt.Errorf("%w: delta index %d is negative", ErrInvalidResponse, p.Index)
	}
	if err := p.Metadata.Validate(); err != nil {
		return fmt.Errorf("%w: delta metadata: %w", ErrInvalidResponse, err)
	}
	if !utf8.ValidString(p.Text) {
		return fmt.Errorf("%w: delta text is not valid UTF-8", ErrInvalidResponse)
	}
	fields := make([]string, 0, 6)
	if p.Text != "" {
		fields = append(fields, "text")
	}
	if p.Media != nil {
		fields = append(fields, "media")
	}
	if len(p.ReasoningState) != 0 {
		fields = append(fields, "reasoning_state")
	}
	if p.ToolCall != nil {
		fields = append(fields, "tool_call")
	}
	if p.Discovery != nil {
		fields = append(fields, "tool_discovery")
	}
	if p.Citation != nil {
		fields = append(fields, "citation")
	}
	if !deltaKinds.Matches(string(p.Kind), fields...) {
		return fmt.Errorf("%w: %s delta carries no payload or one its kind does not allow", ErrInvalidResponse, p.Kind)
	}
	return p.validateCarriedPayload()
}

func (p PartDelta) validateCarriedPayload() error {
	switch {
	case p.Media != nil:
		if err := p.Media.Validate(); err != nil {
			return fmt.Errorf("%w: media delta: %w", ErrInvalidResponse, err)
		}
	case p.ToolCall != nil:
		if err := p.ToolCall.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidResponse, err)
		}
	case p.Citation != nil:
		if err := p.Citation.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidResponse, err)
		}
	case p.Discovery != nil:
		if err := p.Discovery.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidResponse, err)
		}
	}
	return nil
}

func (p PartDelta) MarshalJSON() ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(wirePartDelta(p), jsonv2.Deterministic(true))
}

func (p *PartDelta) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wirePartDelta)(p), ErrInvalidResponse, "part delta", func(candidate *wirePartDelta) error {
		return (*PartDelta)(candidate).Validate()
	})
}

// ResponseDelta is one independently owned stream increment. Usage is a
// cumulative snapshot; an optional finish reason marks the terminal increment.
type ResponseDelta struct {
	Parts           []PartDelta       `json:"parts,omitempty"`
	MessageMetadata metadata.Map      `json:"message_metadata,omitzero"`
	FinishReason    FinishReason      `json:"finish_reason,omitempty"`
	Metadata        *ResponseMetadata `json:"metadata,omitzero"`
}

func (r *ResponseDelta) Clone() *ResponseDelta {
	if r == nil {
		return nil
	}
	clone := &ResponseDelta{
		Parts:           make([]PartDelta, len(r.Parts)),
		MessageMetadata: r.MessageMetadata.Clone(),
		FinishReason:    r.FinishReason,
	}
	for index := range r.Parts {
		clone.Parts[index] = r.Parts[index].Clone()
	}
	if r.Metadata != nil {
		clone.Metadata = r.Metadata.clone()
	}
	return clone
}

func (r *ResponseDelta) Text() string {
	if r == nil {
		return ""
	}
	text := make([]string, 0, len(r.Parts))
	for index := range r.Parts {
		if r.Parts[index].Kind == PartDeltaText {
			text = append(text, r.Parts[index].Text)
		}
	}
	return strings.Join(text, "")
}

func (r *ResponseDelta) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil response delta", ErrInvalidResponse)
	}
	if r.empty() {
		return fmt.Errorf("%w: empty response delta", ErrInvalidResponse)
	}
	for index := range r.Parts {
		if err := r.Parts[index].Validate(); err != nil {
			return fmt.Errorf("%w: parts[%d]: %w", ErrInvalidResponse, index, err)
		}
	}
	if err := r.MessageMetadata.Validate(); err != nil {
		return fmt.Errorf("%w: message metadata: %w", ErrInvalidResponse, err)
	}
	if r.FinishReason != "" && !r.FinishReason.Valid() {
		return fmt.Errorf("%w: unknown finish reason %q", ErrInvalidResponse, r.FinishReason)
	}
	if err := r.Metadata.validate(); err != nil {
		return fmt.Errorf("%w: metadata: %w", ErrInvalidResponse, err)
	}
	return nil
}

func (r *ResponseDelta) empty() bool {
	return len(r.Parts) == 0 && len(r.MessageMetadata) == 0 && r.FinishReason == "" && r.Metadata == nil
}

func (r ResponseDelta) MarshalJSON() ([]byte, error) {
	if err := (&r).Validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(wireResponseDelta(r), jsonv2.Deterministic(true))
}

func (r *ResponseDelta) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireResponseDelta)(r), ErrInvalidResponse, "response delta", func(candidate *wireResponseDelta) error {
		return (*ResponseDelta)(candidate).Validate()
	})
}

type wirePartDelta PartDelta

func (PartDelta) JSONSchemaModel() any { return wirePartDelta{} }

type wireResponseDelta ResponseDelta

func (ResponseDelta) JSONSchemaModel() any { return wireResponseDelta{} }
