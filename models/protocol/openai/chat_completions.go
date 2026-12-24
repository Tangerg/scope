package openai

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"

	openaisdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/packages/param"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/httpguard"
)

const (
	// RequestExtensionKey holds the [RequestFields] of a Chat Completions
	// request.
	RequestExtensionKey = Provider + "/request"
	// StreamChunkExtensionKey holds the chunks of a stream as received.
	StreamChunkExtensionKey = Provider + "/stream_chunk"
)

var (
	_ corechat.Model    = (*ChatCompletions)(nil)
	_ corechat.Streamer = (*ChatCompletions)(nil)
)

// ChatCompletions calls the Chat Completions API of OpenAI or of a compatible
// provider.
type ChatCompletions struct {
	api      *api
	defaults corechat.Options
	dialect  chatDialect
}

const (
	streamOptionsField = "stream_options"
	includeUsageField  = "include_usage"
)

func NewChatCompletions(ctx context.Context, config ChatModelConfig, dialect DialectConfig) (*ChatCompletions, error) {
	if err := requireBindingEndpoint(dialect.Provider, config.BaseURL); err != nil {
		return nil, err
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	boundDialect, err := dialect.bind()
	if err != nil {
		return nil, fmt.Errorf("openai: dialect: %w", err)
	}
	if err = boundDialect.validateOptions(config.DefaultOptions); err != nil {
		return nil, err
	}
	api, err := newAPI(ctx, config.api())
	if err != nil {
		return nil, err
	}
	return &ChatCompletions{
		api:      api,
		defaults: config.DefaultOptions.Clone(),
		dialect:  boundDialect,
	}, nil
}

// ListModels returns the model IDs that the credential can see, in the order of
// the provider. maxModels limits the entries, duplicates included, and
// maxResponseBytes all pages together. Both must be positive. A response with a
// failure status is an [httpguard.ResponseError]. No request is sent again, and
// an error leaves no partial list.
func (c *ChatCompletions) ListModels(ctx context.Context, maxModels int, maxResponseBytes int64) ([]string, error) {
	return c.api.listModels(ctx, maxModels, maxResponseBytes)
}

func (c *ChatCompletions) Call(ctx context.Context, req *corechat.Request) (*corechat.Response, error) {
	return corechat.Collect(c.Stream(ctx, req))
}

func (c *ChatCompletions) Stream(ctx context.Context, req *corechat.Request) iter.Seq2[*corechat.ResponseDelta, error] {
	return func(yield func(*corechat.ResponseDelta, error) bool) {
		params, err := c.buildRequest(req)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}

		var attempts httpguard.Attempts
		stream := c.api.chatCompletionStream(ctx, *params, &attempts)
		defer stream.Close()

		state := newOpenAIStreamState(c.dialect)
		state.params = params
		var terminal *corechat.ResponseDelta
		for stream.Next() {
			response, mapErr := state.mapChunk(stream.Current())
			if mapErr != nil {
				yield(nil, mapErr)
				return
			}
			if state.finished() {
				response, terminal = terminal, response
			}
			if response != nil && !yield(response, nil) {
				return
			}
		}
		if streamErr := errors.Join(ctx.Err(), stream.Err(), stream.Close()); streamErr != nil {
			yield(nil, streamFailure(attempts, streamErr, terminal != nil))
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

func (c *ChatCompletions) buildRequest(req *corechat.Request) (*openaisdk.ChatCompletionNewParams, error) {
	if c == nil || c.api == nil {
		return nil, errors.New("openai: nil ChatCompletions")
	}
	req, err := req.Resolve(c.defaults)
	if err != nil {
		return nil, fmt.Errorf("openai: request: %w", err)
	}
	if req.Discovery != nil {
		return nil, fmt.Errorf("openai chat completions: %w: native tool discovery", errors.ErrUnsupported)
	}
	if err = c.dialect.validateOptions(req.Options); err != nil {
		return nil, err
	}
	params := openaisdk.ChatCompletionNewParams{}
	fields, err := c.dialect.requestExtensionFields(req.Options.Extensions)
	if err != nil {
		return nil, err
	}
	params.SetExtraFields(fields)
	if c.dialect.RequestStreamUsage {
		if usageErr := requestStreamUsage(&params); usageErr != nil {
			return nil, usageErr
		}
	}
	if applyErr := c.applyOptions(req.Options, req.ToolChoice, &params); applyErr != nil {
		return nil, applyErr
	}

	params.Messages, err = mapRequestMessages(req.Messages)
	if err != nil {
		return nil, err
	}
	params.Tools, err = mapToolDefinitions(req.Tools)
	if err != nil {
		return nil, err
	}
	if formatErr := applyChatOutputFormat(req.Options.OutputFormat, &params); formatErr != nil {
		return nil, formatErr
	}
	if prepareErr := c.prepareRequest(req, &params); prepareErr != nil {
		return nil, prepareErr
	}
	return &params, nil
}

func requestStreamUsage(params *openaisdk.ChatCompletionNewParams) error {
	value, supplied := params.ExtraFields()[streamOptionsField]
	if !supplied {
		params.StreamOptions.IncludeUsage = openaisdk.Bool(true)
		return nil
	}
	if value == nil {
		return nil
	}
	options, ok := value.(map[string]any)
	if !ok {
		return errors.New("openai: stream_options must be an object or null")
	}
	include, supplied := options[includeUsageField]
	if !supplied {
		options[includeUsageField] = true
		return nil
	}
	if _, ok := include.(bool); !ok {
		return errors.New("openai: stream_options.include_usage must be a boolean")
	}
	return nil
}

func (c *ChatCompletions) applyOptions(options corechat.Options, toolChoice *corechat.ToolChoice, params *openaisdk.ChatCompletionNewParams) error {
	if options.TopK != nil {
		fields := maps.Clone(params.ExtraFields())
		if fields == nil {
			fields = make(map[string]any)
		}
		fields[chatFieldTopK] = *options.TopK
		params.SetExtraFields(fields)
	}
	if err := c.applyTokenLimit(options.MaxOutputTokens, params); err != nil {
		return err
	}
	params.Model = openaisdk.ChatModel(options.Model)
	params.ReasoningEffort = openaisdk.ReasoningEffort(options.ReasoningEffort)
	params.FrequencyPenalty = optionalFloat(options.FrequencyPenalty)
	params.PresencePenalty = optionalFloat(options.PresencePenalty)
	params.Temperature = optionalFloat(options.Temperature)
	params.TopP = optionalFloat(options.TopP)
	if len(options.Stop) > 0 {
		params.Stop.OfStringArray = slices.Clone(options.Stop)
	}
	if toolChoice != nil {
		params.ToolChoice, params.ParallelToolCalls = mapToolChoice(*toolChoice)
	}
	return nil
}

func optionalFloat(value *float64) param.Opt[float64] {
	if value == nil {
		return param.Opt[float64]{}
	}
	return openaisdk.Float(*value)
}

func mapToolChoice(choice corechat.ToolChoice) (openaisdk.ChatCompletionToolChoiceOptionUnionParam, param.Opt[bool]) {
	var mapped openaisdk.ChatCompletionToolChoiceOptionUnionParam
	switch choice.Mode {
	case corechat.ToolChoiceAuto:
		mapped.OfAuto = openaisdk.String(string(openaisdk.ChatCompletionToolChoiceOptionAutoAuto))
	case corechat.ToolChoiceNone:
		mapped.OfAuto = openaisdk.String(string(openaisdk.ChatCompletionToolChoiceOptionAutoNone))
	case corechat.ToolChoiceRequired:
		mapped.OfAuto = openaisdk.String(string(openaisdk.ChatCompletionToolChoiceOptionAutoRequired))
	case corechat.ToolChoiceNamed:
		mapped = openaisdk.ToolChoiceOptionFunctionToolChoice(openaisdk.ChatCompletionNamedToolChoiceFunctionParam{Name: choice.Name})
	}
	var parallel param.Opt[bool]
	switch choice.Parallelism {
	case corechat.ToolParallelismAllow:
		parallel = openaisdk.Bool(true)
	case corechat.ToolParallelismSingle:
		parallel = openaisdk.Bool(false)
	}
	return mapped, parallel
}

func (c *ChatCompletions) applyTokenLimit(limit *int64, params *openaisdk.ChatCompletionNewParams) error {
	if limit == nil {
		return nil
	}
	switch c.dialect.TokenLimitField {
	case TokenLimitMaxTokens:
		params.MaxTokens = openaisdk.Int(*limit)
	case TokenLimitMaxCompletionTokens:
		params.MaxCompletionTokens = openaisdk.Int(*limit)
	default:
		return errors.New("openai: invalid max token field configuration")
	}
	return nil
}

func (c *ChatCompletions) prepareRequest(req *corechat.Request, params *openaisdk.ChatCompletionNewParams) error {
	if c.dialect.request != nil {
		if err := c.dialect.request.PrepareRequest(req, params); err != nil {
			return fmt.Errorf("openai: request dialect: %w", err)
		}
	}
	if c.dialect.PrepareRequest == nil {
		return nil
	}

	compatible := &CompatibleRequest{extraFields: maps.Clone(params.ExtraFields())}
	if len(params.Messages) != 0 {
		compatible.finalAssistant = params.Messages[len(params.Messages)-1].OfAssistant
	}
	if err := c.dialect.PrepareRequest(req, compatible); err != nil {
		return fmt.Errorf("openai: compatible request dialect: %w", err)
	}
	params.SetExtraFields(compatible.extraFields)
	return nil
}
