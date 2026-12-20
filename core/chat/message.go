package chat

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var (
	ErrInvalidMessage    = errors.New("chat: invalid message")
	ErrInvalidPart       = errors.New("chat: invalid part")
	ErrInvalidToolCall   = errors.New("chat: invalid tool call")
	ErrInvalidToolResult = errors.New("chat: invalid tool result")
)

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

func (Role) JSONSchemaEnum() []string {
	return []string{
		string(RoleSystem),
		string(RoleUser),
		string(RoleAssistant),
		string(RoleTool),
	}
}

func (r Role) Valid() bool { return slices.Contains(r.JSONSchemaEnum(), string(r)) }

func (r Role) allowsPart(kind PartKind) bool {
	switch r {
	case RoleSystem:
		return kind == PartText
	case RoleUser:
		return kind == PartText || kind == PartMedia
	case RoleAssistant:
		return kind == PartText || kind == PartMedia || kind == PartReasoning || kind == PartToolCall || kind == PartDiscovery || kind == PartRefusal
	case RoleTool:
		return kind == PartToolResult
	default:
		return false
	}
}

// Message is one provider-neutral conversation entry. Parts retain their order
// so interleaved assistant text, reasoning, and tool calls round-trip. Clone
// recursively owns every mutable protocol value. Text projection concatenates
// only text parts and deliberately ignores reasoning, media, and tool payloads.
// An assistant entry may contain only native replay metadata when a provider
// completed a server-side action without producing a portable content part.
type Message struct {
	Role     Role         `json:"role"`
	Parts    []Part       `json:"parts"`
	Metadata metadata.Map `json:"metadata,omitzero"`
}

func (m Message) Clone() Message {
	m.detach()
	return m
}

func (m *Message) detach() {
	parts := make([]Part, len(m.Parts))
	copy(parts, m.Parts)
	for i := range parts {
		parts[i].detach()
	}
	m.Parts = parts
	m.Metadata = m.Metadata.Clone()
}

func NewSystemMessage(text string) Message {
	return Message{Role: RoleSystem, Parts: []Part{NewTextPart(text)}}
}

// NewUserMessage copies the parts container and borrows nested values.
func NewUserMessage(parts ...Part) Message {
	return Message{Role: RoleUser, Parts: slices.Clone(parts)}
}

// NewAssistantMessage copies the parts container and borrows nested values.
func NewAssistantMessage(parts ...Part) Message {
	return Message{Role: RoleAssistant, Parts: slices.Clone(parts)}
}

// NewToolMessage preserves one result part per call so a provider can correlate
// a returned batch without inspecting untyped content. Nested output is borrowed.
func NewToolMessage(results ...ToolResult) Message {
	parts := make([]Part, len(results))
	for i := range results {
		parts[i] = NewToolResultPart(results[i])
	}
	return Message{Role: RoleTool, Parts: parts}
}

func (m *Message) Text() string {
	if m == nil {
		return ""
	}
	text := make([]string, 0, len(m.Parts))
	for i := range m.Parts {
		if m.Parts[i].Kind == PartText {
			text = append(text, m.Parts[i].Text)
		}
	}
	return strings.Join(text, "")
}

// HasToolCalls reports whether an assistant proposal needs a tool response.
func (m Message) HasToolCalls() bool {
	for i := range m.Parts {
		if m.Parts[i].Kind == PartToolCall {
			return true
		}
	}
	return false
}

// ToolCalls returns the calls an assistant message proposes, in order.
func (m Message) ToolCalls() []ToolCall {
	var calls []ToolCall
	for i := range m.Parts {
		if m.Parts[i].Kind == PartToolCall {
			calls = append(calls, *m.Parts[i].ToolCall)
		}
	}
	return calls
}

// An opaque part protects its whole message, including earlier portable calls.
type replayKind uint8

const (
	noReplay replayKind = iota
	portableReplay
	nativeReplay
)

func (m *Message) replayKind(nativeDiscovery bool) replayKind {
	if m.Metadata.Len() != 0 {
		return nativeReplay
	}
	kind := noReplay
	for i := range m.Parts {
		p := &m.Parts[i]
		if p.Metadata.Len() != 0 || len(p.ReasoningState) != 0 || p.Kind == PartDiscovery ||
			nativeDiscovery && p.ToolCall != nil && p.ToolCall.Name == ToolSearchName {
			return nativeReplay
		}
		if p.Kind.isToolPart() {
			kind = portableReplay
		}
	}
	return kind
}

// Validate requires each tool call and result ID to be unique within its
// message. The ID is how a result answers its call.
func (m Message) Validate() error {
	if err := m.validateParts(); err != nil {
		return err
	}
	return m.validateEnvelope()
}

func (m *Message) validateEnvelope() error {
	toolParts, err := m.validateRoles()
	if err != nil {
		return err
	}
	if toolParts < 2 {
		return nil
	}
	ids := make(map[string]struct{}, toolParts)
	for i := range m.Parts {
		part := &m.Parts[i]
		id := part.correlationID()
		if id == "" {
			continue
		}
		if _, duplicate := ids[id]; duplicate {
			return fmt.Errorf("%w: parts[%d]: duplicate %s ID %q", ErrInvalidMessage, i, part.Kind, id)
		}
		ids[id] = struct{}{}
	}
	return nil
}

func (m *Message) validateParts() error {
	for i := range m.Parts {
		if err := m.Parts[i].Validate(); err != nil {
			return fmt.Errorf("%w: parts[%d]: %w", ErrInvalidMessage, i, err)
		}
	}
	return nil
}

func (m *Message) validateRoles() (int, error) {
	if !m.Role.Valid() {
		return 0, fmt.Errorf("%w: unknown role %q", ErrInvalidMessage, m.Role)
	}
	if len(m.Parts) == 0 && (m.Role != RoleAssistant || m.Metadata.Len() == 0) {
		return 0, fmt.Errorf("%w: role %q requires at least one part", ErrInvalidMessage, m.Role)
	}
	tools := 0
	for i := range m.Parts {
		part := &m.Parts[i]
		if !m.Role.allowsPart(part.Kind) {
			return 0, fmt.Errorf("%w: role %q does not allow part kind %q", ErrInvalidMessage, m.Role, part.Kind)
		}
		if part.Kind.isToolPart() {
			tools++
		}
	}
	return tools, nil
}

func (m *Message) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := m.validateEnvelope(); err != nil {
		return err
	}
	return encode(encoder, (*wireMessage)(m), ErrInvalidMessage)
}

func (m *Message) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireMessage)(m), ErrInvalidMessage, "chat message", func(value *wireMessage) error {
		return (*Message)(value).validateEnvelope()
	})
}

type wireMessage Message

func (Message) JSONSchemaModel() any { return wireMessage{} }
