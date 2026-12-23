package moonshot

import (
	"errors"
	"fmt"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/protocol/openai"
)

const (
	reasoningEffortLow    = "low"
	reasoningEffortHigh   = "high"
	reasoningEffortMax    = "max"
	thinkingField         = "thinking"
	promptCacheKeyField   = "prompt_cache_key"
	safetyIdentifierField = "safety_identifier"
)

const RequestExtensionKey = Provider + "/request"

const partialMessageField = "partial"

// ThinkingType turns the thinking of a Kimi K2 model on or off.
type ThinkingType string

const (
	ThinkingEnabled  ThinkingType = "enabled"
	ThinkingDisabled ThinkingType = "disabled"
)

// ThinkingKeep selects how much earlier thinking a Kimi K2 model still sees.
type ThinkingKeep string

const ThinkingKeepAll ThinkingKeep = "all"

type Thinking struct {
	Type ThinkingType `json:"type"`
	Keep ThinkingKeep `json:"keep,omitempty"`
}

func (t Thinking) Validate() error {
	switch t.Type {
	case ThinkingEnabled, ThinkingDisabled:
	default:
		return fmt.Errorf("thinking.type must be %q or %q", ThinkingEnabled, ThinkingDisabled)
	}
	switch t.Keep {
	case "", ThinkingKeepAll:
	default:
		return fmt.Errorf("thinking.keep must be %q when set", ThinkingKeepAll)
	}
	if t.Type == ThinkingDisabled && t.Keep != "" {
		return fmt.Errorf("thinking.keep requires thinking.type %q", ThinkingEnabled)
	}
	return nil
}

// ChatRequestOptions holds the request fields of Kimi that Core does not have.
// It goes under [RequestExtensionKey].
type ChatRequestOptions struct {
	Thinking         *Thinking `json:"thinking,omitzero"`
	PromptCacheKey   string    `json:"prompt_cache_key,omitempty"`
	SafetyIdentifier string    `json:"safety_identifier,omitempty"`
	Partial          *bool     `json:"partial,omitzero"`
}

// ValidateFor also checks request: its model limits the reasoning options, and
// Partial requires a last message of the assistant with text only.
func (c ChatRequestOptions) ValidateFor(request *corechat.Request) error {
	options := request.Options
	if c.Partial != nil {
		if !finalAssistantTextPrefix(request.Messages) {
			return errors.New("partial requires a final assistant text prefix")
		}
		if *c.Partial && options.OutputFormat != nil && options.OutputFormat.Type == corechat.OutputFormatJSON {
			return errors.New("partial cannot be combined with JSON output mode")
		}
	}
	if c.Thinking != nil {
		if err := c.Thinking.Validate(); err != nil {
			return err
		}
	}
	switch options.ReasoningEffort {
	case "", reasoningEffortLow, reasoningEffortHigh, reasoningEffortMax:
	default:
		return fmt.Errorf("options.reasoning_effort has unsupported value %q", options.ReasoningEffort)
	}
	return c.validateModel(options)
}

func (c ChatRequestOptions) validateModel(options corechat.Options) error {
	model := options.Model
	switch model {
	case ModelK3, ModelK31Pro, ModelK31ProHighSpeed:
		if c.Thinking != nil {
			return fmt.Errorf("model %q does not accept thinking; use reasoning_effort", model)
		}
	case "kimi-k2.7-code", "kimi-k2.7-code-highspeed":
		if options.ReasoningEffort != "" {
			return fmt.Errorf("model %q does not accept reasoning_effort", model)
		}
		// These models keep all thinking, with or without thinking.keep.
		if c.Thinking != nil && c.Thinking.Type != ThinkingEnabled {
			return fmt.Errorf("model %q only accepts thinking type %q", model, ThinkingEnabled)
		}
	case "kimi-k2.6":
		if options.ReasoningEffort != "" {
			return fmt.Errorf("model %q does not accept reasoning_effort", model)
		}
	}
	return nil
}

func prepareOpenAIRequest(source *corechat.Request, target *openai.CompatibleRequest) error {
	options, _, err := source.Options.Extensions.Decode[ChatRequestOptions](RequestExtensionKey)
	if err != nil {
		return err
	}
	if err := options.ValidateFor(source); err != nil {
		return fmt.Errorf("moonshot: extension %q: %w", RequestExtensionKey, err)
	}
	if options.Thinking != nil {
		if err := target.SetExtraField(thinkingField, options.Thinking); err != nil {
			return err
		}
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
			return err
		}
	}
	return nil
}

func finalAssistantTextPrefix(messages []corechat.Message) bool {
	if len(messages) == 0 || messages[len(messages)-1].Role != corechat.RoleAssistant {
		return false
	}
	for _, part := range messages[len(messages)-1].Parts {
		if part.Kind != corechat.PartText {
			return false
		}
	}
	return true
}
