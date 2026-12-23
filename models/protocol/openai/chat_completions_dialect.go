package openai

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	openaisdk "github.com/openai/openai-go/v4"
	"github.com/samber/lo"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
)

const (
	CompatibleRequestExtensionSuffix = "/openai_request"
	CompatibleStreamExtensionSuffix  = "/openai_stream_chunk"
)

const (
	assistantFieldRole         = "role"
	assistantFieldContent      = "content"
	assistantFieldName         = "name"
	assistantFieldToolCalls    = "tool_calls"
	assistantFieldFunctionCall = "function_call"
	assistantFieldRefusal      = "refusal"
	assistantFieldAudio        = "audio"
)

type requestDialect interface {
	PrepareRequest(source *corechat.Request, target *openaisdk.ChatCompletionNewParams) error
}

type responseDialect interface {
	ReasoningDeltas(source openaisdk.ChatCompletionChunkChoiceDelta, sequence uint64) ([]reasoningDelta, error)
}

type reasoningDelta struct {
	block string
	part  corechat.Part
}

// CompatibleRequest takes the fields that a [DialectConfig] adds to a request.
// It refuses a field that Core owns.
type CompatibleRequest struct {
	extraFields    map[string]any
	finalAssistant *openaisdk.ChatCompletionAssistantMessageParam
}

// SetExtraField sets a top-level field of the request.
func (c *CompatibleRequest) SetExtraField(name string, value any) error {
	if err := validateChatExtraField(name); err != nil {
		return err
	}
	if c.extraFields == nil {
		c.extraFields = make(map[string]any)
	}
	c.extraFields[name] = value
	return nil
}

// SetFinalAssistantExtraField sets a field of the last message, which must be
// one of the assistant, for example to have the model continue it.
func (c *CompatibleRequest) SetFinalAssistantExtraField(name string, value any) error {
	if c.finalAssistant == nil {
		return errors.New("openai: final message must be an assistant message")
	}
	if name == "" || strings.TrimSpace(name) != name {
		return errors.New("openai: assistant extra field name must be nonblank and unpadded")
	}
	switch name {
	case assistantFieldRole, assistantFieldContent, assistantFieldName, assistantFieldToolCalls, assistantFieldFunctionCall, assistantFieldRefusal, assistantFieldAudio:
		return fmt.Errorf("openai: assistant field %q: %w", name, metadata.ErrCoreOwnedField)
	}
	fields := c.finalAssistant.ExtraFields()
	if _, exists := fields[name]; exists {
		return fmt.Errorf("openai: assistant field %q already has a projection", name)
	}
	fields = maps.Clone(fields)
	if fields == nil {
		fields = make(map[string]any)
	}
	fields[name] = value
	c.finalAssistant.SetExtraFields(fields)
	return nil
}

// DialectConfig describes how a provider differs from OpenAI. PrepareRequest
// reads source, whose options already include the defaults, and changes only
// target.
type DialectConfig struct {
	// Provider is the namespace for request extensions, response metadata, and
	// reasoning that goes back to the provider.
	Provider        string
	PrepareRequest  func(source *corechat.Request, target *CompatibleRequest) error
	TokenLimitField TokenLimitField
	// RequestStreamUsage sends stream_options.include_usage. Set it for an
	// endpoint that reports no token usage without it.
	RequestStreamUsage bool
	// SupportsTopK sends Options.TopK, which is an error otherwise.
	SupportsTopK bool
	// NativeOutputFormat reports whether the endpoint supports an output
	// format; an unsupported one fails with
	// [corechat.ErrUnsupportedOutputFormat]. Nil supports all formats of
	// OpenAI.
	NativeOutputFormat func(corechat.OutputFormatType) bool
	// DisableRawRequestExtension refuses raw request fields, for a provider
	// that documents only a part of OpenAI's request.
	DisableRawRequestExtension bool
	// IgnoredOptions lists the options that the endpoint accepts but ignores.
	// Setting one is an error.
	IgnoredOptions []ChatOption
	// MaxTemperature is the highest temperature that the provider documents, if
	// it is lower than OpenAI's. A higher one is an error.
	MaxTemperature *float64
	// ReasoningEfforts lists the reasoning efforts of the provider. Nil selects
	// those of OpenAI.
	ReasoningEfforts []corechat.ReasoningEffort
	// Reasoning states how the provider sends reasoning. Nil means that it
	// sends none.
	Reasoning ReasoningWire
}

// ReasoningWire is a [TextReasoningConfig] or a [ReasoningDetailsConfig].
type ReasoningWire interface {
	Validate() error
	bind(provider string) (requestDialect, func() responseDialect, error)
}

func (d DialectConfig) Validate() error {
	if err := metadata.ValidateExtensionNamespace(d.Provider); err != nil {
		return fmt.Errorf("provider: %w", err)
	}
	if !d.TokenLimitField.Valid() {
		return fmt.Errorf("token limit field %q is invalid", d.TokenLimitField)
	}
	for index, effort := range d.ReasoningEfforts {
		if err := effort.Validate(); err != nil || effort == "" {
			return fmt.Errorf("reasoning effort %d %q is invalid", index, effort)
		}
	}
	if d.Reasoning == nil {
		return nil
	}
	if lo.IsNil(d.Reasoning) {
		return errors.New("reasoning wire must not be a nil pointer")
	}
	return d.Reasoning.Validate()
}

func (d DialectConfig) bind() (chatDialect, error) {
	if err := d.Validate(); err != nil {
		return chatDialect{}, err
	}
	d.IgnoredOptions = slices.Clone(d.IgnoredOptions)
	d.ReasoningEfforts = slices.Clone(d.ReasoningEfforts)
	if d.MaxTemperature != nil {
		d.MaxTemperature = new(*d.MaxTemperature)
	}
	bound := chatDialect{DialectConfig: d}
	if d.Reasoning != nil {
		request, response, err := d.Reasoning.bind(d.Provider)
		if err != nil {
			return chatDialect{}, err
		}
		bound.request, bound.response = request, response
	}
	return bound, nil
}

type chatDialect struct {
	DialectConfig
	request  requestDialect
	response func() responseDialect
}

func (c chatDialect) validateOptions(options corechat.Options) error {
	for _, option := range []struct {
		name ChatOption
		set  bool
	}{
		{ChatOptionFrequencyPenalty, options.FrequencyPenalty != nil},
		{ChatOptionPresencePenalty, options.PresencePenalty != nil},
		{ChatOptionReasoningEffort, options.ReasoningEffort != ""},
		{ChatOptionTemperature, options.Temperature != nil},
		{ChatOptionTopP, options.TopP != nil},
	} {
		if option.set && slices.Contains(c.IgnoredOptions, option.name) {
			return fmt.Errorf("openai: %s ignores %s, so setting it would have no effect", c.Provider, option.name)
		}
	}
	if options.TopK != nil && !c.SupportsTopK {
		return fmt.Errorf("openai: options.top_k is not supported by %s Chat Completions", c.Provider)
	}
	if limit := c.MaxTemperature; options.Temperature != nil && limit != nil && *options.Temperature > *limit {
		return fmt.Errorf("openai: %s documents a temperature range up to %g, so %v is refused rather than sent out of range",
			c.Provider, *limit, *options.Temperature)
	}
	efforts := c.ReasoningEfforts
	if efforts == nil {
		efforts = openAIReasoningEfforts
	}
	if err := validateReasoningEffort(options.ReasoningEffort, efforts); err != nil {
		return err
	}
	if format := options.OutputFormat; format != nil {
		if c.NativeOutputFormat != nil && !c.NativeOutputFormat(format.Type) {
			return fmt.Errorf("%w: openai-compatible endpoint does not support %q", corechat.ErrUnsupportedOutputFormat, format.Type)
		}
		if _, err := mapChatOutputFormat(format); err != nil {
			return err
		}
	}
	_, err := c.requestExtensionFields(options.Extensions)
	return err
}

func (c chatDialect) requestExtensionFields(extensions metadata.Extensions) (map[string]any, error) {
	extensionKey := protocolRequestExtensionKey(c.Provider)
	if c.DisableRawRequestExtension {
		if _, supplied, err := extensions.Decode[any](extensionKey); err != nil {
			return nil, err
		} else if supplied {
			return nil, fmt.Errorf("openai: extension %q is not supported by this provider", extensionKey)
		}
		return nil, nil
	}
	fields, err := decodeRequestFields(extensions, extensionKey)
	if err != nil {
		return nil, err
	}
	for name := range fields {
		if err := validateChatExtraField(name); err != nil {
			return nil, fmt.Errorf("openai: extension %q: %w", extensionKey, err)
		}
	}
	return fields, nil
}

// ChatOption names an option of Core by its field in the request.
type ChatOption string

const (
	ChatOptionFrequencyPenalty ChatOption = "frequency_penalty"
	ChatOptionPresencePenalty  ChatOption = "presence_penalty"
	ChatOptionReasoningEffort  ChatOption = "reasoning_effort"
	ChatOptionTemperature      ChatOption = "temperature"
	ChatOptionTopP             ChatOption = "top_p"
)

// TokenLimitField is the request field that carries Options.MaxOutputTokens.
type TokenLimitField string

const (
	TokenLimitMaxTokens           TokenLimitField = "max_tokens"
	TokenLimitMaxCompletionTokens TokenLimitField = "max_completion_tokens"
)

func (t TokenLimitField) Valid() bool {
	return t == TokenLimitMaxTokens || t == TokenLimitMaxCompletionTokens
}

func (t TokenLimitField) String() string { return string(t) }

func protocolRequestExtensionKey(provider string) string {
	if provider == Provider {
		return RequestExtensionKey
	}
	return provider + CompatibleRequestExtensionSuffix
}

func protocolStreamChunkExtensionKey(provider string) string {
	if provider == Provider {
		return StreamChunkExtensionKey
	}
	return provider + CompatibleStreamExtensionSuffix
}

func wireMessageCount(message corechat.Message) int {
	if message.Role == corechat.RoleTool {
		return len(message.Parts)
	}
	return 1
}
