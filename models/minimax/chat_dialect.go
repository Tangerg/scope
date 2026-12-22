package minimax

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/protocol/openai"
)

const (
	RequestExtensionKey = Provider + "/request"
	reasoningSplitField = "reasoning_split"
	thinkingField       = "thinking"
	serviceTierField    = "service_tier"
)

const (
	reasoningEffortLow    corechat.ReasoningEffort = "low"
	reasoningEffortMedium corechat.ReasoningEffort = "medium"
	reasoningEffortHigh   corechat.ReasoningEffort = "high"
	reasoningEffortXHigh  corechat.ReasoningEffort = "xhigh"
	reasoningEffortMax    corechat.ReasoningEffort = "max"
)

// ThinkingType controls MiniMax-M3 thinking. M2.x models ignore disabled and
// always think according to the official protocol.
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

// ChatRequestOptions contains MiniMax request fields without a provider-neutral
// Core equivalent.
type ChatRequestOptions struct {
	Thinking       ThinkingType `json:"thinking,omitempty"`
	ReasoningSplit *bool        `json:"reasoning_split,omitzero"`
	ServiceTier    ServiceTier  `json:"service_tier,omitempty"`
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

// MiniMax otherwise embeds thinking in answer content inside <think> tags.
func prepareOpenAIRequest(source *corechat.Request, target *openai.CompatibleRequest) error {
	if err := openai.RequestStreamUsage(source, target); err != nil {
		return err
	}
	if err := validateReasoningEffort(target.Model(), source.Options.ReasoningEffort); err != nil {
		return err
	}
	extension, err := decodeRequestOptions(source.Options)
	if err != nil {
		return err
	}
	if err := extension.validateFor(target.Model()); err != nil {
		return err
	}
	if err := target.SetExtraField(reasoningSplitField, extension.ReasoningSplit == nil || *extension.ReasoningSplit); err != nil {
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
	if err := validateReasoningEffort(source.Options.Model, source.Options.ReasoningEffort); err != nil {
		return err
	}
	encoded, err := jsonv2.Marshal(fields)
	if err != nil {
		return err
	}
	var native struct {
		Thinking    *thinkingConfig `json:"thinking"`
		ServiceTier ServiceTier     `json:"service_tier"`
	}
	if err := jsonv2.Unmarshal(encoded, &native); err != nil {
		return fmt.Errorf("minimax: model controls: %w", err)
	}
	controls := ChatRequestOptions{ServiceTier: native.ServiceTier}
	if native.Thinking != nil {
		controls.Thinking = native.Thinking.Type
	}
	if err := controls.Validate(); err != nil {
		return err
	}
	if err := controls.validateFor(source.Options.Model); err != nil {
		return err
	}
	if len(source.Options.Stop) != 0 {
		return errors.New("minimax: Messages ignores options.stop")
	}
	return nil
}

func validateReasoningEffort(model string, effort corechat.ReasoningEffort) error {
	if effort == "" {
		return nil
	}
	if model != ModelM31Flash {
		return fmt.Errorf("minimax: model %q does not support options.reasoning_effort", model)
	}
	switch effort {
	case reasoningEffortLow, reasoningEffortMedium, reasoningEffortHigh, reasoningEffortXHigh, reasoningEffortMax:
		return nil
	default:
		return fmt.Errorf("minimax: model %q does not support reasoning effort %q", model, effort)
	}
}

func (c ChatRequestOptions) validateFor(model string) error {
	if model != ModelM31Flash {
		return nil
	}
	switch {
	case c.Thinking == ThinkingDisabled:
		return fmt.Errorf("minimax: model %q requires adaptive thinking", model)
	case c.ReasoningSplit != nil && !*c.ReasoningSplit:
		return fmt.Errorf("minimax: model %q requires reasoning_split", model)
	case c.ServiceTier != "":
		return fmt.Errorf("minimax: model %q does not support service_tier", model)
	default:
		return nil
	}
}
