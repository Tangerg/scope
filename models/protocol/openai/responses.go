package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"

	"github.com/openai/openai-go/v4/responses"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/httpguard"
)

const (
	ResponsesRequestExtensionSuffix  = "/responses_request"
	ResponsesResponseExtensionSuffix = "/responses_response"
	// ResponsesStreamEventExtensionSuffix ends the key of the stream events as
	// received, which [ResponsesDialect].PreserveStreamEvents keeps.
	ResponsesStreamEventExtensionSuffix = "/responses_stream_event"
	ResponsesRequestExtensionKey        = Provider + ResponsesRequestExtensionSuffix
	ResponsesResponseExtensionKey       = Provider + ResponsesResponseExtensionSuffix
	responsesItemTypeMessage            = "message"
	responsesItemTypeReasoning          = "reasoning"
	responsesItemTypeFunctionCall       = "function_call"
	responsesContentTypeText            = "output_text"
	responsesContentTypeRefusal         = "refusal"
	responsesIncompleteMaxTokens        = "max_output_tokens"
	responsesIncompleteMaxMessages      = "max_messages"
	responsesIncompleteFiltered         = "content_filter"
)

// Responses calls the Responses API of OpenAI or of a compatible provider.
type Responses struct {
	api      *api
	defaults corechat.Options
	dialect  ResponsesDialect
}

var (
	_ corechat.Model    = (*Responses)(nil)
	_ corechat.Streamer = (*Responses)(nil)
)

func NewResponses(ctx context.Context, config ChatModelConfig, dialect ResponsesDialect) (*Responses, error) {
	if err := requireBindingEndpoint(dialect.Provider, config.BaseURL); err != nil {
		return nil, err
	}
	if err := dialect.Validate(); err != nil {
		return nil, err
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if err := dialect.validateOptions(config.DefaultOptions); err != nil {
		return nil, err
	}
	api, err := newAPI(ctx, config.api())
	if err != nil {
		return nil, err
	}
	return &Responses{api: api, defaults: config.DefaultOptions.Clone(), dialect: dialect}, nil
}

// ListModels is that of [ChatCompletions.ListModels].
func (r *Responses) ListModels(ctx context.Context, maxModels int, maxResponseBytes int64) ([]string, error) {
	return r.api.listModels(ctx, maxModels, maxResponseBytes)
}

func (r *Responses) Call(ctx context.Context, req *corechat.Request) (*corechat.Response, error) {
	return corechat.Collect(r.Stream(ctx, req))
}

func (r *Responses) SupportsToolDiscovery(mode corechat.ToolDiscoveryMode) bool {
	return r != nil && r.dialect.Provider == Provider && (mode == corechat.ToolDiscoveryHosted || mode == corechat.ToolDiscoveryClient)
}

// CountInputTokens asks the provider how many input tokens req has.
func (r *Responses) CountInputTokens(ctx context.Context, req *corechat.Request) (int64, error) {
	params, _, err := r.buildResponsesRequest(req)
	if err != nil {
		return 0, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	count, err := r.api.responseInputTokensCount(ctx, projectResponsesInputTokenCount(params))
	return count, invocation.FailureOf(err)
}

func (r *Responses) Stream(ctx context.Context, req *corechat.Request) iter.Seq2[*corechat.ResponseDelta, error] {
	return func(yield func(*corechat.ResponseDelta, error) bool) {
		params, discovery, err := r.buildResponsesRequest(req)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}
		var attempts httpguard.Attempts
		stream := r.api.responseNewStream(ctx, *params, &attempts)
		defer stream.Close()

		state := newResponsesStreamState(r.dialect.Provider, &attempts)
		state.discovery = discovery
		var terminal *corechat.ResponseDelta
		for stream.Next() {
			if terminal != nil {
				yield(nil, fmt.Errorf("%w: openai responses: event after terminal response", corechat.ErrInvalidResponse))
				return
			}
			response, mapErr := state.addEvent(stream.Current())
			if mapErr != nil {
				yield(nil, invocation.FailureOf(mapErr))
				return
			}
			if r.dialect.PreserveStreamEvents {
				if response == nil {
					response = &corechat.ResponseDelta{}
				}
				if response.Metadata == nil {
					response.Metadata = &corechat.ResponseMetadata{}
				}
				if err := response.Metadata.Extra.Set(r.dialect.Provider+ResponsesStreamEventExtensionSuffix, json.RawMessage(stream.Current().RawJSON())); err != nil {
					yield(nil, err)
					return
				}
			}
			if response == nil {
				continue
			}
			if response.FinishReason != "" {
				terminal = response
				continue
			}
			if !yield(response, nil) {
				return
			}
		}
		if streamErr := errors.Join(ctx.Err(), stream.Err(), stream.Close()); streamErr != nil {
			yield(nil, streamFailure(attempts, streamErr, terminal != nil))
			return
		}
		if terminal == nil {
			yield(nil, fmt.Errorf("%w: openai responses: stream ended without a terminal response", corechat.ErrInvalidResponse))
			return
		}
		yield(terminal, nil)
	}
}

func (r *Responses) buildResponsesRequest(req *corechat.Request) (*responses.ResponseNewParams, *responsesDiscovery, error) {
	if r == nil || r.api == nil {
		return nil, nil, errors.New("openai responses: nil Responses")
	}
	projection, err := newResponsesRequestProjection(req, r.defaults, r.dialect)
	if err != nil {
		return nil, nil, err
	}
	params, err := projection.project()
	return params, projection.discovery, err
}
