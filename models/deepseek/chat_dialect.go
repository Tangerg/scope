package deepseek

import (
	"errors"
	"fmt"
	"regexp"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/protocol/openai"
)

const (
	logProbsField      = "logprobs"
	topLogProbsField   = "top_logprobs"
	streamOptionsField = "stream_options"
	includeUsageField  = "include_usage"
	userIDField        = "user_id"
)

const (
	maximumStopSequences     = 16
	maximumStopSequenceBytes = 512
	maximumTools             = 128
	maximumTopLogProbs       = 20
	maximumUserIDLength      = 512
	minimumFlashThinkingTopP = 0.95
	reasoningEffortNone      = corechat.ReasoningEffort("none")
	reasoningEffortLow       = corechat.ReasoningEffort("low")
	reasoningEffortHigh      = corechat.ReasoningEffort("high")
	reasoningEffortMax       = corechat.ReasoningEffort("max")
)

// Namespacing preserves provider-specific data without promoting it into the
// shared Core protocol or colliding with another provider.
const RequestExtensionKey = Provider + "/request"

var userIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// RequestOptions contains documented DeepSeek Chat Completions fields that
// have no provider-neutral Core equivalent. Store it in
// [corechat.Options.Extensions] under [RequestExtensionKey].
type RequestOptions struct {
	LogProbs     *bool  `json:"logprobs,omitzero"`
	TopLogProbs  *int64 `json:"top_logprobs,omitzero"`
	IncludeUsage *bool  `json:"include_usage,omitzero"`
	UserID       string `json:"user_id,omitempty"`
}

func prepareRequest(request *corechat.Request, target *openai.CompatibleRequest) error {
	options, _, err := request.Options.Extensions.Decode[RequestOptions](RequestExtensionKey)
	if err != nil {
		return err
	}
	if err := options.ValidateFor(request, target.Stream()); err != nil {
		return err
	}
	if options.LogProbs != nil {
		if err := target.SetExtraField(logProbsField, *options.LogProbs); err != nil {
			return err
		}
	}
	if options.TopLogProbs != nil {
		if err := target.SetExtraField(topLogProbsField, *options.TopLogProbs); err != nil {
			return err
		}
	}
	if options.IncludeUsage != nil {
		if err := target.SetExtraField(streamOptionsField, map[string]bool{
			includeUsageField: *options.IncludeUsage,
		}); err != nil {
			return err
		}
	}
	if options.UserID != "" {
		if err := target.SetExtraField(userIDField, options.UserID); err != nil {
			return err
		}
	}
	return nil
}

// ValidateFor admits these options for request, whose tools and tool choice
// DeepSeek constrains too.
func (r RequestOptions) ValidateFor(request *corechat.Request, stream bool) error {
	thinkingEnabled := request.Options.ReasoningEffort != reasoningEffortNone
	if err := validateGeneration(request.Options, thinkingEnabled); err != nil {
		return err
	}
	if err := validateTools(request, thinkingEnabled); err != nil {
		return err
	}
	return r.validate(stream)
}

func validateGeneration(generation corechat.Options, thinkingEnabled bool) error {
	switch generation.ReasoningEffort {
	// DeepSeek maps minimal to low and medium or xhigh to high, so those words
	// would silently become another level; only its own levels are admitted.
	case "", reasoningEffortNone, reasoningEffortLow, reasoningEffortHigh, reasoningEffortMax:
	default:
		return fmt.Errorf("options.reasoning_effort has unsupported value %q", generation.ReasoningEffort)
	}
	if generation.FrequencyPenalty != nil {
		return errors.New("options.frequency_penalty is deprecated and unsupported by DeepSeek")
	}
	if generation.PresencePenalty != nil {
		return errors.New("options.presence_penalty is deprecated and unsupported by DeepSeek")
	}
	if thinkingEnabled && generation.Temperature != nil {
		return errors.New("options.temperature has no effect while DeepSeek thinking is enabled")
	}
	if generation.TopP != nil {
		if err := validateTopP(generation.Model, thinkingEnabled, *generation.TopP); err != nil {
			return err
		}
	}
	if len(generation.Stop) > maximumStopSequences {
		return fmt.Errorf("options.stop must contain at most %d sequences for DeepSeek", maximumStopSequences)
	}
	for index, sequence := range generation.Stop {
		if len(sequence) > maximumStopSequenceBytes {
			return fmt.Errorf("options.stop[%d] must contain at most %d bytes for DeepSeek", index, maximumStopSequenceBytes)
		}
	}
	return nil
}

func validateTools(request *corechat.Request, thinkingEnabled bool) error {
	if len(request.Tools) > maximumTools {
		return fmt.Errorf("tools must contain at most %d functions for DeepSeek", maximumTools)
	}
	if choice := request.ToolChoice; thinkingEnabled && choice != nil && (choice.Mode == corechat.ToolChoiceRequired || choice.Mode == corechat.ToolChoiceNamed) {
		return errors.New("options.tool_choice required and named modes are not supported while DeepSeek thinking is enabled")
	}
	return nil
}

func (r RequestOptions) validate(stream bool) error {
	if r.TopLogProbs != nil {
		if *r.TopLogProbs < 0 || *r.TopLogProbs > maximumTopLogProbs {
			return fmt.Errorf("top_logprobs must be between 0 and %d", maximumTopLogProbs)
		}
		if r.LogProbs == nil || !*r.LogProbs {
			return errors.New("top_logprobs requires logprobs=true")
		}
	}
	if r.IncludeUsage != nil && !stream {
		return errors.New("include_usage is valid only for streaming requests")
	}
	if r.UserID != "" {
		if len(r.UserID) > maximumUserIDLength {
			return fmt.Errorf("user_id must contain at most %d characters", maximumUserIDLength)
		}
		if !userIDPattern.MatchString(r.UserID) {
			return errors.New("user_id may contain only ASCII letters, digits, hyphens, and underscores")
		}
	}
	return nil
}

func validateTopP(model string, thinkingEnabled bool, value float64) error {
	switch model {
	case "":
		// Defaults may leave the model to the request. Admission checks the
		// resolved model before dispatch instead of guessing its sampling policy.
		return nil
	case ModelFlash:
		if !thinkingEnabled {
			return errors.New("options.top_p has no effect while DeepSeek Flash thinking is disabled")
		}
		if value < minimumFlashThinkingTopP {
			return fmt.Errorf("options.top_p must be at least %g while DeepSeek Flash thinking is enabled", minimumFlashThinkingTopP)
		}
	case ModelV4Pro:
		if thinkingEnabled {
			return errors.New("options.top_p has no effect while DeepSeek V4 Pro thinking is enabled")
		}
	default:
		return fmt.Errorf("options.top_p is unsupported for model %q: its sampling policy is unknown", model)
	}
	return nil
}
