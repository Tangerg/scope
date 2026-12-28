package minimax

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const (
	RequestExtensionKey = Provider + "/request"
	thinkingField       = "thinking"
	serviceTierField    = "service_tier"
)

// ThinkingType turns the thinking of a model, such as [ModelM3], on or off.
type ThinkingType string

const (
	ThinkingAdaptive ThinkingType = "adaptive"
	ThinkingDisabled ThinkingType = "disabled"
)

type thinkingConfig struct {
	Type ThinkingType `json:"type"`
}

type ServiceTier string

const (
	ServiceTierStandard ServiceTier = "standard"
	ServiceTierPriority ServiceTier = "priority"
)

// ChatRequestOptions holds the request fields of MiniMax that Core does not
// have. It goes under [RequestExtensionKey].
type ChatRequestOptions struct {
	Thinking    ThinkingType `json:"thinking,omitempty"`
	ServiceTier ServiceTier  `json:"service_tier,omitempty"`
}

func prepareOpenAIRequest(source *chat.Request, target *openaiprotocol.CompatibleRequest) error {
	extension, _, err := source.Options.Extensions.Decode[ChatRequestOptions](RequestExtensionKey)
	if err != nil {
		return err
	}
	if extension.Thinking != "" {
		if err := target.SetExtraField(thinkingField, thinkingConfig{Type: extension.Thinking}); err != nil {
			return err
		}
	}
	if extension.ServiceTier != "" {
		if err := target.SetExtraField(serviceTierField, extension.ServiceTier); err != nil {
			return err
		}
	}
	return nil
}

func prepareAnthropicRequest(source *chat.Request, _ map[string]any) error {
	if choice := source.ToolChoice; choice != nil && choice.Mode != chat.ToolChoiceAuto {
		return fmt.Errorf("minimax: Messages tool choice %q: %w", choice.Mode, errors.ErrUnsupported)
	}
	if len(source.Options.Stop) != 0 {
		return errors.New("minimax: Messages ignores options.stop")
	}
	if source.Options.TopK != nil {
		return errors.New("minimax: Messages ignores options.top_k")
	}
	return nil
}
