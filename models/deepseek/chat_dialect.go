package deepseek

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const (
	logProbsField    = "logprobs"
	topLogProbsField = "top_logprobs"
	userIDField      = "user_id"
)

const RequestExtensionKey = Provider + "/request"

// RequestOptions holds the request fields of DeepSeek that Core does not have.
// It goes under [RequestExtensionKey].
type RequestOptions struct {
	LogProbs    *bool  `json:"logprobs,omitzero"`
	TopLogProbs *int64 `json:"top_logprobs,omitzero"`
	UserID      string `json:"user_id,omitempty"`
}

func prepareRequest(request *chat.Request, target *openaiprotocol.CompatibleRequest) error {
	options, _, err := request.Options.Extensions.Decode[RequestOptions](RequestExtensionKey)
	if err != nil {
		return err
	}
	if err := rejectReplacedOptions(request.Options); err != nil {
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
	if options.UserID != "" {
		if err := target.SetExtraField(userIDField, options.UserID); err != nil {
			return err
		}
	}
	return nil
}

func rejectReplacedOptions(options chat.Options) error {
	switch options.ReasoningEffort {
	case "none":
		return nil
	case "minimal", "medium", "xhigh", "ultra":
		return fmt.Errorf("deepseek: DeepSeek runs options.reasoning_effort %q as another level", options.ReasoningEffort)
	}
	if options.Temperature != nil {
		return errors.New("deepseek: options.temperature has no effect while DeepSeek thinks")
	}
	return nil
}
