package anthropic

import (
	"errors"
	"fmt"

	corechat "github.com/Tangerg/scope/core/chat"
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
func NewThinkingPart(text string, signature []byte) (corechat.Part, error) {
	if len(signature) == 0 {
		return corechat.Part{}, errors.New("anthropic: thinking signature is required")
	}
	part := corechat.NewReasoningPart(text, signature)
	if err := setProtocolReasoningState(&part.Metadata, Provider, ReasoningBlockThinking); err != nil {
		return corechat.Part{}, err
	}
	return part, nil
}

// NewRedactedThinkingPart returns a thinking block whose content only Anthropic
// can read. data is required.
func NewRedactedThinkingPart(data []byte) (corechat.Part, error) {
	if len(data) == 0 {
		return corechat.Part{}, errors.New("anthropic: redacted thinking data is required")
	}
	part := corechat.NewReasoningPart("", data)
	if err := setProtocolReasoningState(&part.Metadata, Provider, ReasoningBlockRedacted); err != nil {
		return corechat.Part{}, err
	}
	return part, nil
}

// ReasoningBlockKindOf returns the type of the Anthropic reasoning block in
// part, and false if part has none.
func ReasoningBlockKindOf(part corechat.Part) (ReasoningBlockKind, bool, error) {
	return reasoningBlockKindFor(part, Provider)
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

func reasoningBlockKindFor(part corechat.Part, provider string) (ReasoningBlockKind, bool, error) {
	if part.Kind != corechat.PartReasoning {
		return "", false, nil
	}
	issuer, found, err := part.Metadata.Decode[string](protocolReasoningProviderKey)
	if err != nil {
		return "", found, fmt.Errorf("anthropic: reasoning issuer: %w", err)
	}
	if !found || issuer != provider {
		return "", false, nil
	}
	kind, found, err := part.Metadata.Decode[ReasoningBlockKind](protocolReasoningKindKey)
	if err != nil {
		return "", found, fmt.Errorf("anthropic: reasoning metadata: %w", err)
	}
	if !found {
		return "", false, nil
	}
	switch kind {
	case ReasoningBlockThinking, ReasoningBlockRedacted:
		if len(part.ReasoningState) == 0 {
			return "", true, errors.New("anthropic: reasoning replay state is empty")
		}
		return kind, true, nil
	default:
		return "", true, fmt.Errorf("anthropic: unknown reasoning block kind %q", kind)
	}
}
