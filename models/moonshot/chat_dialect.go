package moonshot

import (
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const (
	promptCacheKeyField   = "prompt_cache_key"
	safetyIdentifierField = "safety_identifier"
	partialMessageField   = "partial"
)

const RequestExtensionKey = Provider + "/request"

// ChatRequestOptions holds the request fields of Kimi that Core does not have.
// It goes under [RequestExtensionKey]. Partial has the model continue the last
// message, which must be one of the assistant. Kimi advises against it together
// with [chat.OutputFormatJSON].
type ChatRequestOptions struct {
	PromptCacheKey   string `json:"prompt_cache_key,omitempty"`
	SafetyIdentifier string `json:"safety_identifier,omitempty"`
	Partial          *bool  `json:"partial,omitzero"`
}

func prepareOpenAIRequest(source *chat.Request, target *openaiprotocol.CompatibleRequest) error {
	options, _, err := source.Options.Extensions.Decode[ChatRequestOptions](RequestExtensionKey)
	if err != nil {
		return err
	}
	if options.PromptCacheKey != "" {
		if err := target.SetExtraField(promptCacheKeyField, options.PromptCacheKey); err != nil {
			return err
		}
	}
	if options.SafetyIdentifier != "" {
		if err := target.SetExtraField(safetyIdentifierField, options.SafetyIdentifier); err != nil {
			return err
		}
	}
	if options.Partial != nil {
		if err := target.SetFinalAssistantExtraField(partialMessageField, *options.Partial); err != nil {
			return fmt.Errorf("moonshot: partial: %w", err)
		}
	}
	return nil
}
