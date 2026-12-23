package bedrock

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"iter"
	"math"
	"net/http"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
)

const (
	RequestExtensionKey = Provider + "/request"
	// ChatMessageStopExtensionKey holds the messageStop event as received.
	ChatMessageStopExtensionKey = Provider + "/message_stop"
	// ChatMetadataExtensionKey holds the metadata event as received, with its
	// usage, metrics, and trace.
	ChatMetadataExtensionKey = Provider + "/metadata"
)

// ChatRequestOptions holds the request fields of Converse that Core does not
// have. It goes under [RequestExtensionKey].
type ChatRequestOptions struct {
	AdditionalModelRequestFields      metadata.Map      `json:"additional_model_request_fields,omitempty"`
	AdditionalModelResponseFieldPaths []string          `json:"additional_model_response_field_paths,omitempty"`
	Guardrail                         *GuardrailOptions `json:"guardrail,omitzero"`
	PerformanceLatency                string            `json:"performance_latency,omitempty"`
	RequestMetadata                   map[string]string `json:"request_metadata,omitempty"`
	ServiceTier                       string            `json:"service_tier,omitempty"`
}

func (c ChatRequestOptions) Validate() error {
	if err := validateAdditionalModelRequestFields(c.AdditionalModelRequestFields); err != nil {
		return err
	}
	if c.Guardrail != nil && (c.Guardrail.Identifier == "" || c.Guardrail.Version == "") {
		return errors.New("bedrock: guardrail requires identifier and version")
	}
	return nil
}

type GuardrailOptions struct {
	Identifier     string `json:"identifier"`
	Version        string `json:"version"`
	Trace          string `json:"trace,omitempty"`
	ProcessingMode string `json:"processing_mode,omitempty"`
}

type ChatConfig struct {
	DefaultOptions corechat.Options
	Region         string
	BaseURL        string
	HTTPClient     *http.Client
	Credentials    *Credentials
}

func (c ChatConfig) Validate() error {
	if err := c.DefaultOptions.Validate(); err != nil {
		return fmt.Errorf("bedrock: DefaultOptions: %w", err)
	}
	_, err := admitOptions(c.DefaultOptions)
	return err
}

func admitOptions(options corechat.Options) (ChatRequestOptions, error) {
	if options.FrequencyPenalty != nil || options.PresencePenalty != nil || options.TopK != nil {
		return ChatRequestOptions{}, errors.New("bedrock: frequency_penalty, presence_penalty, and top_k are not supported by Converse inference configuration")
	}
	if options.ReasoningEffort != "" {
		return ChatRequestOptions{}, fmt.Errorf("bedrock: options.reasoning_effort %q is not supported by this Converse binding", options.ReasoningEffort)
	}
	if options.MaxOutputTokens != nil && *options.MaxOutputTokens > math.MaxInt32 {
		return ChatRequestOptions{}, fmt.Errorf("bedrock: options.max_output_tokens %d exceeds the int32 Converse accepts", *options.MaxOutputTokens)
	}
	if options.OutputFormat != nil && options.OutputFormat.Type == corechat.OutputFormatJSON {
		return ChatRequestOptions{}, fmt.Errorf("%w: bedrock Converse does not support %q", corechat.ErrUnsupportedOutputFormat, options.OutputFormat.Type)
	}
	native, _, err := options.Extensions.Decode[ChatRequestOptions](RequestExtensionKey)
	if err != nil {
		return ChatRequestOptions{}, err
	}
	return native, native.Validate()
}

var (
	_ corechat.Model    = (*Chat)(nil)
	_ corechat.Streamer = (*Chat)(nil)
)

type converseAPI interface {
	converseStream(ctx context.Context, params bedrockruntime.ConverseStreamInput) (*bedrockruntime.ConverseStreamEventStream, error)
}

// Chat calls the Converse API of Bedrock.
type Chat struct {
	api      converseAPI
	defaults corechat.Options
}

func NewChat(ctx context.Context, config ChatConfig) (*Chat, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	api, err := newAPI(ctx, apiConfig{
		Region:      config.Region,
		BaseURL:     config.BaseURL,
		HTTPClient:  config.HTTPClient,
		Credentials: config.Credentials,
	})
	if err != nil {
		return nil, err
	}
	return &Chat{api: api, defaults: config.DefaultOptions.Clone()}, nil
}

func (c *Chat) Call(ctx context.Context, req *corechat.Request) (*corechat.Response, error) {
	return corechat.Collect(c.Stream(ctx, req))
}

func (c *Chat) Stream(ctx context.Context, req *corechat.Request) iter.Seq2[*corechat.ResponseDelta, error] {
	return func(yield func(*corechat.ResponseDelta, error) bool) {
		input, err := c.buildConverseStreamInput(req)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}
		stream, err := c.api.converseStream(ctx, *input)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err})
			return
		}
		closeStream := sync.OnceValue(stream.Close)
		defer func() { _ = closeStream() }()

		// Converse sends the usage after messageStop.
		state := newConverseStream(aws.ToString(input.ModelId))
		var terminal *corechat.ResponseDelta
		for event := range stream.Events() {
			response, include, mapErr := state.add(event)
			if mapErr != nil {
				yield(nil, mapErr)
				return
			}
			if !include {
				continue
			}
			if state.terminated() {
				response, terminal = terminal, response
			}
			if response != nil && !yield(response, nil) {
				return
			}
		}
		if streamErr := errors.Join(closeStream(), stream.Err(), ctx.Err()); streamErr != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: streamErr})
			return
		}
		terminal, err = state.complete(terminal)
		if err != nil {
			yield(nil, err)
			return
		}
		yield(terminal, nil)
	}
}

func (c *Chat) buildConverseStreamInput(req *corechat.Request) (*bedrockruntime.ConverseStreamInput, error) {
	if c == nil || c.api == nil {
		return nil, errors.New("bedrock: nil Chat")
	}
	req, err := req.Resolve(c.defaults)
	if err != nil {
		return nil, fmt.Errorf("bedrock: request: %w", err)
	}
	if req.Discovery != nil {
		return nil, fmt.Errorf("bedrock: %w: native tool discovery", errors.ErrUnsupported)
	}
	native, err := admitOptions(req.Options)
	if err != nil {
		return nil, err
	}
	system, messages, err := mapProtocolMessages(req.Messages)
	if err != nil {
		return nil, err
	}
	tools, err := mapProtocolTools(req.Tools, req.ToolChoice)
	if err != nil {
		return nil, err
	}
	if tools == nil {
		if err = refuseToolHistory(messages); err != nil {
			return nil, err
		}
	}
	output, err := mapOutputFormat(req.Options.OutputFormat)
	if err != nil {
		return nil, err
	}
	input := &bedrockruntime.ConverseStreamInput{
		ModelId:                           aws.String(req.Options.Model),
		AdditionalModelResponseFieldPaths: native.AdditionalModelResponseFieldPaths,
		GuardrailConfig:                   mapGuardrailOptions(native.Guardrail),
		InferenceConfig:                   mapInferenceOptions(req.Options),
		Messages:                          messages,
		OutputConfig:                      output,
		PerformanceConfig:                 mapPerformanceOptions(native.PerformanceLatency),
		RequestMetadata:                   native.RequestMetadata,
		ServiceTier:                       mapServiceTier(native.ServiceTier),
		System:                            system,
		ToolConfig:                        tools,
	}
	if !native.AdditionalModelRequestFields.IsZero() {
		encoded, err := jsonv2.Marshal(native.AdditionalModelRequestFields)
		if err != nil {
			return nil, err
		}
		input.AdditionalModelRequestFields, err = documentFromJSON(encoded)
		if err != nil {
			return nil, err
		}
	}
	return input, nil
}
