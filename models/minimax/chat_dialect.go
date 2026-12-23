package minimax

import (
	"errors"
	"fmt"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/protocol/openai"
)

const (
	RequestExtensionKey = Provider + "/request"
	thinkingField       = "thinking"
	serviceTierField    = "service_tier"

	reasoningEffortNone corechat.ReasoningEffort = "none"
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

func (c ChatRequestOptions) Validate() error {
	switch c.Thinking {
	case "", ThinkingAdaptive, ThinkingDisabled:
	default:
		return fmt.Errorf("thinking must be %q or %q", ThinkingAdaptive, ThinkingDisabled)
	}
	switch c.ServiceTier {
	case "", ServiceTierStandard, ServiceTierPriority:
	default:
		return fmt.Errorf("service_tier must be %q or %q", ServiceTierStandard, ServiceTierPriority)
	}
	return nil
}

func decodeRequestOptions(options corechat.Options) (ChatRequestOptions, error) {
	native, _, err := options.Extensions.Decode[ChatRequestOptions](RequestExtensionKey)
	if err != nil {
		return ChatRequestOptions{}, err
	}
	if err := native.Validate(); err != nil {
		return ChatRequestOptions{}, fmt.Errorf("minimax: extension %q: %w", RequestExtensionKey, err)
	}
	return native, nil
}

func prepareOpenAIRequest(source *corechat.Request, target *openai.CompatibleRequest) error {
	extension, err := decodeRequestOptions(source.Options)
	if err != nil {
		return err
	}
	if err := validateForModel(source.Options, extension.ServiceTier != ""); err != nil {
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

func prepareAnthropicRequest(source *corechat.Request, fields map[string]any) error {
	if choice := source.ToolChoice; choice != nil && choice.Mode != corechat.ToolChoiceAuto {
		return fmt.Errorf("minimax: Messages tool choice %q: %w", choice.Mode, errors.ErrUnsupported)
	}
	if len(source.Options.Stop) != 0 {
		return errors.New("minimax: Messages ignores options.stop")
	}
	_, hasServiceTier := fields[serviceTierField]
	return validateForModel(source.Options, hasServiceTier)
}

func validateForModel(options corechat.Options, hasServiceTier bool) error {
	effort := options.ReasoningEffort
	switch {
	case options.Model == ModelM3 && effort != "" && effort != reasoningEffortNone:
		return fmt.Errorf("minimax: model %q ignores options.reasoning_effort %q", options.Model, effort)
	case options.Model == ModelM31Flash && hasServiceTier:
		return fmt.Errorf("minimax: model %q ignores service_tier", options.Model)
	default:
		return nil
	}
}
