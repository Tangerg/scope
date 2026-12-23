package chat

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"unicode/utf8"

	corecontent "github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

type PartKind string

const (
	PartText       PartKind = PartKind(corecontent.Text)
	PartMedia      PartKind = PartKind(corecontent.Media)
	PartReasoning  PartKind = "reasoning"
	PartToolCall   PartKind = "tool_call"
	PartToolResult PartKind = "tool_result"
	PartDiscovery  PartKind = "tool_discovery"
	PartRefusal    PartKind = "refusal"
)

var partKinds = Part{}.JSONSchemaConstraints().Union

func (PartKind) JSONSchemaEnum() []string { return partKinds.Values() }

func (p PartKind) Valid() bool { return slices.Contains(p.JSONSchemaEnum(), string(p)) }

func (p PartKind) isToolPart() bool {
	return p == PartToolCall || p == PartToolResult
}

// Part is a tagged protocol value. Kind selects exactly one payload shape:
// Text, Media, reasoning Text/ReasoningState, ToolCall, or ToolResult. Citations
// annotate only text parts. Metadata retains JSON-safe, part-scoped provider
// state without weakening the common semantic payload.
type Part struct {
	Kind           PartKind               `json:"kind"`
	Text           string                 `json:"text,omitempty" jsonschema:"minLength=1"`
	Media          *media.Media           `json:"media,omitzero"`
	ReasoningState []byte                 `json:"reasoning_state,omitempty" jsonschema:"minLength=1"`
	ToolCall       *ToolCall              `json:"tool_call,omitzero"`
	ToolResult     *ToolResult            `json:"tool_result,omitzero"`
	Discovery      *ToolDiscoveryItem     `json:"tool_discovery,omitzero"`
	Citations      []corecontent.Citation `json:"citations,omitempty"`
	Metadata       metadata.Map           `json:"metadata,omitzero"`
}

func (Part) JSONSchemaConstraints() jsonschema.Constraints {
	union := corecontent.Block{}.JSONSchemaConstraints().Union
	union.Variants = append(union.Variants,
		jsonschema.Variant{Value: string(PartReasoning), Required: []string{"text"}, Optional: []string{"reasoning_state"}},
		jsonschema.Variant{Value: string(PartReasoning), Required: []string{"reasoning_state"}, Optional: []string{"text"}},
		jsonschema.Variant{Value: string(PartToolCall), Required: []string{"tool_call"}},
		jsonschema.Variant{Value: string(PartToolResult), Required: []string{"tool_result"}},
		jsonschema.Variant{Value: string(PartDiscovery), Required: []string{"tool_discovery"}},
		jsonschema.Variant{Value: string(PartRefusal), Required: []string{"text"}},
	)
	return jsonschema.Constraints{Union: union}
}

func (p Part) Clone() Part {
	p.detach()
	return p
}

func (p *Part) detach() {
	p.ReasoningState = slices.Clone(p.ReasoningState)
	p.Media = p.Media.Clone()
	p.Metadata = p.Metadata.Clone()
	p.Citations = slices.Clone(p.Citations)
	p.Discovery = p.Discovery.Clone()
	if p.ToolCall != nil {
		p.ToolCall = new(*p.ToolCall)
	}
	if p.ToolResult != nil {
		result := p.ToolResult.Clone()
		p.ToolResult = &result
	}
}

// NewTextPart establishes the text payload shape; aggregate validation rejects
// empty text.
func NewTextPart(text string) Part {
	return Part{Kind: PartText, Text: text}
}

// NewMediaPart borrows value. Use Clone when independent ownership is needed.
func NewMediaPart(value *media.Media) Part {
	return Part{Kind: PartMedia, Media: value}
}

// NewReasoningPart copies opaque replay state alongside visible reasoning.
func NewReasoningPart(text string, state []byte) Part {
	return Part{Kind: PartReasoning, Text: text, ReasoningState: slices.Clone(state)}
}

func NewToolCallPart(call ToolCall) Part {
	return Part{Kind: PartToolCall, ToolCall: new(call)}
}

// NewToolResultPart copies result and borrows its nested content.
func NewToolResultPart(result ToolResult) Part {
	return Part{Kind: PartToolResult, ToolResult: new(result)}
}

func NewToolDiscoveryPart(item ToolDiscoveryItem) Part {
	return Part{Kind: PartDiscovery, Discovery: item.Clone()}
}

func NewRefusalPart(text string) Part {
	return Part{Kind: PartRefusal, Text: text}
}

// NewContentPart carries a content block, the shared text-or-media value chat
// parts and tool output both use; it borrows the block's nested values.
func NewContentPart(block corecontent.Block) Part {
	return Part{Kind: PartKind(block.Kind), Text: block.Text, Media: block.Media, Citations: block.Citations, Metadata: block.Metadata}
}

// Content projects a text or media part as the content block that owns its
// rules; chat control parts are not content.
func (p Part) Content() (corecontent.Block, bool) {
	if p.Kind != PartText && p.Kind != PartMedia {
		return corecontent.Block{}, false
	}
	return corecontent.Block{Kind: corecontent.Kind(p.Kind), Text: p.Text, Media: p.Media, Citations: p.Citations, Metadata: p.Metadata}, true
}

func (p *Part) sameToolPart(other *Part) bool {
	if p.Kind != other.Kind || !p.Metadata.Equal(other.Metadata) {
		return false
	}
	if p.Kind == PartToolCall {
		return *p.ToolCall == *other.ToolCall
	}
	return p.ToolResult.sameOutcome(other.ToolResult)
}

func (p *Part) correlationID() string {
	switch {
	case p.Kind == PartToolCall && p.ToolCall != nil:
		return p.ToolCall.ID
	case p.Kind == PartToolResult && p.ToolResult != nil:
		return p.ToolResult.ID
	default:
		return ""
	}
}

func (p Part) Validate() error {
	if err := p.validatePayload(); err != nil {
		return err
	}
	if p.ToolResult != nil {
		if err := p.ToolResult.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidPart, err)
		}
	}
	return nil
}

func (p *Part) validatePayload() error {
	fields := make([]string, 0, 7)
	if len(p.ReasoningState) != 0 {
		fields = append(fields, "reasoning_state")
	}
	if p.ToolCall != nil {
		fields = append(fields, "tool_call")
	}
	if p.Discovery != nil {
		fields = append(fields, "tool_discovery")
	}
	if p.ToolResult != nil {
		fields = append(fields, "tool_result")
	}
	if block, ok := p.Content(); ok {
		if len(fields) != 0 {
			return fmt.Errorf("%w: content cannot carry control fields", ErrInvalidPart)
		}
		if err := block.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidPart, err)
		}
		return nil
	}
	if p.Text != "" {
		fields = append(fields, "text")
	}
	if p.Media != nil {
		fields = append(fields, "media")
	}
	if len(p.Citations) != 0 {
		fields = append(fields, "citations")
	}

	if !partKinds.Matches(string(p.Kind), fields...) {
		return fmt.Errorf("%w: payload does not match kind %q", ErrInvalidPart, p.Kind)
	}
	if !utf8.ValidString(p.Text) {
		return fmt.Errorf("%w: text is not valid UTF-8", ErrInvalidPart)
	}
	var err error
	switch p.Kind {
	case PartToolCall:
		err = p.ToolCall.Validate()
	case PartDiscovery:
		err = p.Discovery.Validate()
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidPart, err)
	}
	return nil
}

func (p *Part) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := p.validatePayload(); err != nil {
		return err
	}
	return encode(encoder, (*wirePart)(p), ErrInvalidPart)
}

func (p *Part) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wirePart)(p), ErrInvalidPart, "chat part", func(value *wirePart) error {
		return (*Part)(value).validatePayload()
	})
}

type wirePart Part

func (Part) JSONSchemaModel() any { return wirePart{} }
