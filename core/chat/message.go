package chat

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Tangerg/scope/core/internal/wirejson"
	"github.com/Tangerg/scope/core/metadata"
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
	clone := Message{
		Role:     m.Role,
		Parts:    make([]Part, len(m.Parts)),
		Metadata: m.Metadata.Clone(),
	}
	for index := range m.Parts {
		clone.Parts[index] = m.Parts[index].Clone()
	}
	return clone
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

func (m *Message) hasNativeReplay(nativeDiscovery bool) bool {
	if m.Metadata.Len() != 0 {
		return true
	}
	for i := range m.Parts {
		p := &m.Parts[i]
		if p.Metadata.Len() != 0 || len(p.ReasoningState) != 0 || p.Kind == PartDiscovery ||
			nativeDiscovery && p.ToolCall != nil && p.ToolCall.Name == ToolSearchName {
			return true
		}
	}
	return false
}

// Validate requires each tool call and result ID to be unique within its
// message. The ID is how a result answers its call.
func (m Message) Validate() error {
	if !m.Role.Valid() {
		return fmt.Errorf("%w: unknown role %q", ErrInvalidMessage, m.Role)
	}
	if len(m.Parts) == 0 && (m.Role != RoleAssistant || m.Metadata.Len() == 0) {
		return fmt.Errorf("%w: role %q requires at least one part", ErrInvalidMessage, m.Role)
	}
	ids := make(map[string]struct{})
	for i := range m.Parts {
		part := m.Parts[i]
		if err := part.Validate(); err != nil {
			return fmt.Errorf("%w: parts[%d]: %w", ErrInvalidMessage, i, err)
		}
		if !m.Role.allowsPart(part.Kind) {
			return fmt.Errorf("%w: role %q does not allow part kind %q", ErrInvalidMessage, m.Role, part.Kind)
		}
		id, correlated := part.correlationID()
		if !correlated {
			continue
		}
		if _, duplicate := ids[id]; duplicate {
			return fmt.Errorf("%w: parts[%d]: duplicate %s ID %q", ErrInvalidMessage, i, part.Kind, id)
		}
		ids[id] = struct{}{}
	}
	return nil
}

func (m Message) MarshalJSON() ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(wireMessage(m), jsonv2.Deterministic(true))
}

func (m *Message) UnmarshalJSON(data []byte) error {
	return wirejson.Decode(data, (*wireMessage)(m), ErrInvalidMessage, "chat message", func(value *wireMessage) error {
		return (*Message)(value).Validate()
	})
}

type wireMessage Message

func (Message) JSONSchemaModel() any { return wireMessage{} }
