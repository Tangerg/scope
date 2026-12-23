package openai

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared/constant"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
)

// ResponsesDialect describes how a provider of the Responses API differs from
// OpenAI. PrepareRequest reads the request, whose options already include the
// defaults, and changes only its second argument.
type ResponsesDialect struct {
	Provider                   string
	PrepareRequest             func(*corechat.Request, *CompatibleResponsesRequest) error
	DisableRawRequestExtension bool
	PreserveStreamEvents       bool
}

func (r ResponsesDialect) Validate() error { return metadata.ValidateExtensionNamespace(r.Provider) }

func (r ResponsesDialect) validateOptions(options corechat.Options) error {
	if options.FrequencyPenalty != nil || options.PresencePenalty != nil || options.TopK != nil || len(options.Stop) != 0 {
		return errors.New("openai responses: frequency_penalty, presence_penalty, top_k, and stop are not supported")
	}
	if err := validateReasoningEffort(options.ReasoningEffort, openAIReasoningEfforts); err != nil {
		return err
	}
	if options.OutputFormat != nil {
		if _, err := mapResponsesOutputFormat(options.OutputFormat); err != nil {
			return err
		}
	}
	_, err := r.requestExtension(options.Extensions)
	return err
}

func (r ResponsesDialect) requestExtension(extensions metadata.Extensions) (responses.ResponseNewParams, error) {
	extensionKey := r.Provider + ResponsesRequestExtensionSuffix
	if err := rejectCoreOwnedResponsesExtension(extensions, extensionKey); err != nil {
		return responses.ResponseNewParams{}, err
	}
	native, found, err := extensions.Decode[responses.ResponseNewParams](extensionKey)
	if err != nil {
		return responses.ResponseNewParams{}, err
	}
	if found && r.DisableRawRequestExtension {
		return responses.ResponseNewParams{}, fmt.Errorf("%s: raw Responses request extension is not supported", r.Provider)
	}
	return native, nil
}

// CompatibleResponsesRequest takes the fields that a [ResponsesDialect] adds to
// a request. BuiltInTools follow the function tools. An empty list that is not
// nil is sent even if there are no tools.
type CompatibleResponsesRequest struct {
	Include      []string
	Store        *bool
	BuiltInTools []json.RawMessage
	extraFields  map[string]any
}

func (c CompatibleResponsesRequest) Validate() error {
	for index, raw := range c.BuiltInTools {
		var tool struct {
			Type string `json:"type"`
		}
		if err := jsonv2.Unmarshal(raw, &tool); err != nil {
			return fmt.Errorf("openai responses: built-in tools[%d]: %w", index, err)
		}
		if tool.Type == "" || tool.Type == string(constant.ValueOf[constant.Function]()) {
			return fmt.Errorf("openai responses: built-in tools[%d] must name a native tool; function tools belong to request.Tools", index)
		}
	}
	return nil
}

func (c *CompatibleResponsesRequest) SetExtraField(name string, value any) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(name) != name {
		return errors.New("openai responses: extra field name must be nonempty without surrounding whitespace")
	}
	if responsesRequestField(name).typedOwner() {
		return fmt.Errorf("openai responses: extra field %q already has a typed owner", name)
	}
	if c.extraFields == nil {
		c.extraFields = make(map[string]any)
	}
	c.extraFields[name] = value
	return nil
}
