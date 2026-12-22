package bedrock

import (
	"errors"
	"fmt"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
)

const reasoningKindKey = Provider + "/reasoning_kind"

type ReasoningBlockKind string

// The vocabulary is closed because these kinds classify reasoning blocks the
// service returns. A redacted block carries no readable text but must still
// round trip intact, so it cannot be folded into the text kind.
const (
	ReasoningBlockText     ReasoningBlockKind = "reasoning_text"
	ReasoningBlockRedacted ReasoningBlockKind = "redacted_content"
)

// NewReasoningPart preserves the signature Bedrock requires when reasoning is
// replayed in a later request.
func NewReasoningPart(text string, signature []byte) (corechat.Part, error) {
	if text == "" || len(signature) == 0 {
		return corechat.Part{}, errors.New("bedrock: reasoning text and signature are required")
	}
	part := corechat.NewReasoningPart(text, signature)
	if err := setReasoningKind(&part.Metadata, ReasoningBlockText); err != nil {
		return corechat.Part{}, err
	}
	return part, nil
}

// NewRedactedReasoningPart preserves an opaque Bedrock reasoning block without
// pretending its content is readable text.
func NewRedactedReasoningPart(content []byte) (corechat.Part, error) {
	if len(content) == 0 {
		return corechat.Part{}, errors.New("bedrock: redacted reasoning content is required")
	}
	part := corechat.NewReasoningPart("", content)
	if err := setReasoningKind(&part.Metadata, ReasoningBlockRedacted); err != nil {
		return corechat.Part{}, err
	}
	return part, nil
}

// ReasoningBlockKindOf reports whether part contains Bedrock-issued reasoning.
// Text without a signature is display-only and is omitted from later requests.
func ReasoningBlockKindOf(part corechat.Part) (ReasoningBlockKind, bool, error) {
	kind, found, err := part.Metadata.Decode[ReasoningBlockKind](reasoningKindKey)
	if err != nil {
		return "", found, fmt.Errorf("bedrock: reasoning metadata: %w", err)
	}
	if !found {
		return "", false, nil
	}
	switch kind {
	case ReasoningBlockText, ReasoningBlockRedacted:
		return kind, true, nil
	default:
		return "", true, fmt.Errorf("bedrock: unknown reasoning block kind %q", kind)
	}
}

// setReasoningKind records the kind [ReasoningBlockKindOf] reads back, on a
// complete part or a streamed delta alike.
func setReasoningKind(target *metadata.Map, kind ReasoningBlockKind) error {
	if err := target.Set(reasoningKindKey, kind); err != nil {
		return fmt.Errorf("bedrock: preserve reasoning kind: %w", err)
	}
	return nil
}
