package perplexity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/protocol/openai"
)

const (
	agentEffortFast                     = "fast"
	agentEffortLow                      = "low"
	agentEffortMedium                   = "medium"
	agentEffortHigh                     = "high"
	agentEffortXHigh                    = "xhigh"
	agentEffortVersionSeparator         = "@"
	agentEffortInvalidVersionCharacters = "@ \t\r\n"
	agentEffortField                    = "effort"
	agentMaxStepsField                  = "max_steps"
)

// RequestOptions holds the request fields of Perplexity that Core does not
// have. It goes under [RequestExtensionKey].
//
// Effort is fast, low, medium, high, or xhigh, and can end in @latest or @ and
// a version. It configures the agent loop, and Options.ReasoningEffort the
// model. Tools holds Perplexity's built-in tools; an empty list that is not nil
// turns them off. Store controls retrieval, not whether Perplexity keeps the
// data.
type RequestOptions struct {
	Effort   string            `json:"effort,omitzero"`
	MaxSteps *int64            `json:"max_steps,omitzero"`
	Store    *bool             `json:"store,omitzero"`
	Tools    []json.RawMessage `json:"tools,omitzero"`
}

func (r RequestOptions) Validate() error {
	if r.Effort != "" {
		name, version, versioned := strings.Cut(r.Effort, agentEffortVersionSeparator)
		switch name {
		case agentEffortFast, agentEffortLow, agentEffortMedium, agentEffortHigh, agentEffortXHigh:
		default:
			return fmt.Errorf("perplexity: unsupported agent effort %q", r.Effort)
		}
		if versioned && (version == "" || strings.ContainsAny(version, agentEffortInvalidVersionCharacters)) {
			return fmt.Errorf("perplexity: invalid agent effort version %q", r.Effort)
		}
	}
	if r.MaxSteps != nil && *r.MaxSteps <= 0 {
		return errors.New("perplexity: max_steps must be positive")
	}
	return (openai.CompatibleResponsesRequest{BuiltInTools: r.Tools}).Validate()
}

func decodeRequestOptions(options corechat.Options) (RequestOptions, error) {
	native, _, err := options.Extensions.Decode[RequestOptions](RequestExtensionKey)
	if err != nil {
		return RequestOptions{}, err
	}
	return native, native.Validate()
}

func prepareRequest(source *corechat.Request, target *openai.CompatibleResponsesRequest) error {
	options, err := decodeRequestOptions(source.Options)
	if err != nil {
		return err
	}
	// reasoning.encrypted_content is an include value of OpenAI, not of the
	// Agent API.
	target.Include = nil
	if options.Effort != "" {
		if err := target.SetExtraField(agentEffortField, options.Effort); err != nil {
			return err
		}
	}
	if options.MaxSteps != nil {
		if err := target.SetExtraField(agentMaxStepsField, *options.MaxSteps); err != nil {
			return err
		}
	}
	target.Store = options.Store
	target.BuiltInTools = options.Tools
	return nil
}
