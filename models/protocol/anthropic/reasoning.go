package anthropic

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
)

// ReasoningBlockKind is the type of an Anthropic reasoning block.
type ReasoningBlockKind string

const (
	ReasoningBlockThinking ReasoningBlockKind = "thinking"
	ReasoningBlockRedacted ReasoningBlockKind = "redacted_thinking"
)

// NewThinkingPart returns a thinking block. The signature that Anthropic issued
// for text is required.
func NewThinkingPart(text string, signature []byte) (chat.Part, error) {
	if len(signature) == 0 {
		return chat.Part{}, errors.New("anthropic: thinking signature is required")
	}
	part := chat.NewReasoningPart(text, signature)
	if err := setProtocolReasoningState(&part.Metadata, Provider, ReasoningBlockThinking); err != nil {
		return chat.Part{}, err
	}
	return part, nil
}

// NewRedactedThinkingPart returns a thinking block whose content only Anthropic
// can read. data is required.
func NewRedactedThinkingPart(data []byte) (chat.Part, error) {
	if len(data) == 0 {
		return chat.Part{}, errors.New("anthropic: redacted thinking data is required")
	}
	part := chat.NewReasoningPart("", data)
	if err := setProtocolReasoningState(&part.Metadata, Provider, ReasoningBlockRedacted); err != nil {
		return chat.Part{}, err
	}
	return part, nil
}

// ReasoningBlockKindOf returns the type of the Anthropic reasoning block in
// part, and false if part has none.
func ReasoningBlockKindOf(part chat.Part) (ReasoningBlockKind, bool, error) {
	kind, found, err := reasoningBlockKindFor(part, Provider)
	if err != nil {
		return "", found, fmt.Errorf("anthropic: %w", err)
	}
	return kind, found, nil
}

func setProtocolReasoningState(target *metadata.Map, provider string, kind ReasoningBlockKind) error {
	if err := target.Set(protocolReasoningProviderKey, provider); err != nil {
		return fmt.Errorf("anthropic: preserve reasoning provider: %w", err)
	}
	if err := target.Set(protocolReasoningKindKey, kind); err != nil {
		return fmt.Errorf("anthropic: preserve reasoning kind: %w", err)
	}
	return nil
}

func reasoningBlockKindFor(part chat.Part, provider string) (ReasoningBlockKind, bool, error) {
	if part.Kind != chat.PartReasoning {
		return "", false, nil
	}
	issuer, found, err := part.Metadata.Decode[string](protocolReasoningProviderKey)
	if err != nil {
		return "", found, fmt.Errorf("reasoning issuer: %w", err)
	}
	if !found || issuer != provider {
		return "", false, nil
	}
	kind, found, err := part.Metadata.Decode[ReasoningBlockKind](protocolReasoningKindKey)
	if err != nil {
		return "", found, fmt.Errorf("reasoning metadata: %w", err)
	}
	if !found {
		return "", false, nil
	}
	switch kind {
	case ReasoningBlockThinking, ReasoningBlockRedacted:
		if len(part.ReasoningState) == 0 {
			return "", true, errors.New("reasoning replay state is empty")
		}
		return kind, true, nil
	default:
		return "", true, fmt.Errorf("unknown reasoning block kind %q", kind)
	}
}
