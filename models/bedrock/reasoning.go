package bedrock

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
)

const reasoningKindKey = Provider + "/reasoning_kind"

type ReasoningBlockKind string

const (
	ReasoningBlockText     ReasoningBlockKind = "reasoning_text"
	ReasoningBlockRedacted ReasoningBlockKind = "redacted_content"
)

// NewReasoningPart returns a reasoning block. The signature that Bedrock
// returned for text is required.
func NewReasoningPart(text string, signature []byte) (chat.Part, error) {
	if text == "" || len(signature) == 0 {
		return chat.Part{}, errors.New("bedrock: reasoning text and signature are required")
	}
	part := chat.NewReasoningPart(text, signature)
	if err := setReasoningKind(&part.Metadata, ReasoningBlockText); err != nil {
		return chat.Part{}, err
	}
	return part, nil
}

// NewRedactedReasoningPart returns a reasoning block whose content only the
// provider can read. content is required.
func NewRedactedReasoningPart(content []byte) (chat.Part, error) {
	if len(content) == 0 {
		return chat.Part{}, errors.New("bedrock: redacted reasoning content is required")
	}
	part := chat.NewReasoningPart("", content)
	if err := setReasoningKind(&part.Metadata, ReasoningBlockRedacted); err != nil {
		return chat.Part{}, err
	}
	return part, nil
}

// ReasoningBlockKindOf returns the type of the Bedrock reasoning block in part,
// and false if part has none. A text block without a signature does not go back
// to Bedrock.
func ReasoningBlockKindOf(part chat.Part) (ReasoningBlockKind, bool, error) {
	kind, found, err := decodeReasoningKind(part)
	if err != nil {
		return "", found, fmt.Errorf("bedrock: %w", err)
	}
	return kind, found, nil
}

func decodeReasoningKind(part chat.Part) (ReasoningBlockKind, bool, error) {
	kind, found, err := part.Metadata.Decode[ReasoningBlockKind](reasoningKindKey)
	if err != nil {
		return "", found, fmt.Errorf("reasoning metadata: %w", err)
	}
	if !found {
		return "", false, nil
	}
	switch kind {
	case ReasoningBlockText, ReasoningBlockRedacted:
		return kind, true, nil
	default:
		return "", true, fmt.Errorf("unknown reasoning block kind %q", kind)
	}
}

func setReasoningKind(target *metadata.Map, kind ReasoningBlockKind) error {
	if err := target.Set(reasoningKindKey, kind); err != nil {
		return fmt.Errorf("bedrock: preserve reasoning kind: %w", err)
	}
	return nil
}
