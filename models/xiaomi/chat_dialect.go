package xiaomi

import (
	"errors"
	"fmt"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/models/protocol/openai"
)

const (
	RequestExtensionKey = Provider + "/request"
	thinkingField       = "thinking"
)

// ThinkingType turns the thinking of a MiMo model on or off.
type ThinkingType string

const (
	ThinkingEnabled  ThinkingType = "enabled"
	ThinkingDisabled ThinkingType = "disabled"
)

type thinkingConfig struct {
	Type ThinkingType `json:"type"`
}

// ChatRequestOptions holds the request fields of MiMo that Core does not have.
// It goes under [RequestExtensionKey], for [NewChatCompletions] and
// [NewMessages] alike.
type ChatRequestOptions struct {
	Thinking ThinkingType `json:"thinking,omitempty"`
}

func (c ChatRequestOptions) validateRequest(source *corechat.Request) error {
	if choice := source.ToolChoice; choice != nil && choice.Mode != "" && choice.Mode != corechat.ToolChoiceAuto {
		return fmt.Errorf("xiaomi: tool_choice %q is discarded by MiMo, which serves every request as %q", choice.Mode, corechat.ToolChoiceAuto)
	}
	if c.Thinking == ThinkingDisabled {
		return nil
	}
	if source.Options.Temperature != nil {
		return errors.New("xiaomi: MiMo forces temperature to 1.0 in thinking mode, so options.temperature would have no effect")
	}
	if source.Options.TopP != nil {
		return errors.New("xiaomi: MiMo forces top_p to 0.95 in thinking mode, so options.top_p would have no effect")
	}
	return nil
}

func decodeRequestOptions(source *corechat.Request, nativeKey string) (ChatRequestOptions, error) {
	options, err := decodeExtensions(source.Options.Extensions, nativeKey)
	if err != nil {
		return ChatRequestOptions{}, err
	}
	if err := options.validateRequest(source); err != nil {
		return ChatRequestOptions{}, err
	}
	return options, nil
}

func decodeExtensions(extensions metadata.Extensions, nativeKey string) (ChatRequestOptions, error) {
	fields, _, err := extensions.Decode[map[string]any](nativeKey)
	if err != nil {
		return ChatRequestOptions{}, err
	}
	if _, exists := fields[thinkingField]; exists {
		return ChatRequestOptions{}, fmt.Errorf("xiaomi: extension %q field thinking is owned by %q", nativeKey, RequestExtensionKey)
	}
	options, _, err := extensions.Decode[ChatRequestOptions](RequestExtensionKey)
	return options, err
}

func prepareOpenAIRequest(source *corechat.Request, target *openai.CompatibleRequest) error {
	options, err := decodeRequestOptions(source, OpenAIRequestExtensionKey)
	if err != nil {
		return err
	}
	if options.Thinking == "" {
		return nil
	}
	return target.SetExtraField(thinkingField, thinkingConfig{Type: options.Thinking})
}

func prepareAnthropicRequest(source *corechat.Request, fields map[string]any) error {
	options, err := decodeRequestOptions(source, AnthropicRequestExtensionKey)
	if err != nil {
		return err
	}
	if options.Thinking != "" {
		fields[thinkingField] = thinkingConfig{Type: options.Thinking}
	}
	return nil
}
