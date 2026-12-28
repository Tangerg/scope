package ollama

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

type ChatConfig struct {
	DefaultOptions chat.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (c ChatConfig) Validate() error {
	if err := c.DefaultOptions.Validate(); err != nil {
		return fmt.Errorf("ollama: DefaultOptions: %w", err)
	}
	_, err := mapProtocolOptions(c.DefaultOptions)
	return err
}

var (
	_ chat.Model    = (*Chat)(nil)
	_ chat.Streamer = (*Chat)(nil)
)

type Chat struct {
	api      *api
	defaults chat.Options
}

func NewChat(ctx context.Context, config ChatConfig) (*Chat, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	api, err := newAPI(ctx, apiConfig{BaseURL: config.BaseURL, HTTPClient: config.HTTPClient})
	if err != nil {
		return nil, err
	}
	return &Chat{api: api, defaults: config.DefaultOptions.Clone()}, nil
}

func (c *Chat) Call(ctx context.Context, req *chat.Request) (*chat.Response, error) {
	return chat.Collect(c.Stream(ctx, req))
}

func (c *Chat) Stream(ctx context.Context, req *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
	return func(yield func(*chat.ResponseDelta, error) bool) {
		apiReq, err := c.buildProtocolRequest(req)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}

		mapper := newProtocolResponseMapper()
		consumerStopped := false
		var terminal *chat.ResponseDelta
		err = c.api.chat(ctx, *apiReq, func(chunk nativeChatResponse) error {
			mapped, mapErr := mapper.mapDelta(apiReq.Model, chunk)
			if mapErr != nil {
				return mapErr
			}
			if mapped.FinishReason != "" {
				terminal = mapped
				return nil
			}
			if !yield(mapped, nil) {
				consumerStopped = true
				return context.Canceled
			}
			return nil
		})
		if err != nil {
			switch {
			case consumerStopped:
			case terminal != nil:
				yield(nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err})
			default:
				yield(nil, invocation.FailureOf(err))
			}
			return
		}
		if terminal == nil {
			yield(nil, fmt.Errorf("ollama: stream: %w: missing terminal response", chat.ErrInvalidResponse))
			return
		}
		yield(terminal, nil)
	}
}

func (c *Chat) buildProtocolRequest(req *chat.Request) (*nativeChatRequest, error) {
	if c == nil || c.api == nil {
		return nil, errors.New("ollama: nil Chat")
	}
	return mapProtocolRequest(c.defaults, req)
}
