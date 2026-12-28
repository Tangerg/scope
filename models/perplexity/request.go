package perplexity

import (
	"encoding/json"

	"github.com/Tangerg/scope/core/chat"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const (
	agentEffortField   = "effort"
	agentMaxStepsField = "max_steps"
)

// RequestOptions holds the request fields of Perplexity that Core does not
// have. It goes under [RequestExtensionKey].
//
// Effort is a level of the agent loop, such as low or low@latest, and
// Options.ReasoningEffort one of the model. Tools holds Perplexity's built-in
// tools; an empty list that is not nil turns them off. Store controls
// retrieval, not whether Perplexity keeps the data.
type RequestOptions struct {
	Effort   string            `json:"effort,omitzero"`
	MaxSteps *int64            `json:"max_steps,omitzero"`
	Store    *bool             `json:"store,omitzero"`
	Tools    []json.RawMessage `json:"tools,omitzero"`
}

func (r RequestOptions) Validate() error {
	return (openaiprotocol.CompatibleResponsesRequest{BuiltInTools: r.Tools}).Validate()
}

func decodeRequestOptions(options chat.Options) (RequestOptions, error) {
	native, _, err := options.Extensions.Decode[RequestOptions](RequestExtensionKey)
	if err != nil {
		return RequestOptions{}, err
	}
	return native, native.Validate()
}

func prepareRequest(source *chat.Request, target *openaiprotocol.CompatibleResponsesRequest) error {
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
