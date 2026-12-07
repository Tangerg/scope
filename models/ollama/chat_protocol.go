package ollama

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

type ChatConfig struct {
	DefaultOptions corechat.Options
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
	_ corechat.Model    = (*Chat)(nil)
	_ corechat.Streamer = (*Chat)(nil)
)

type Chat struct {
	api      *api
	defaults corechat.Options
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

func (c *Chat) Call(ctx context.Context, req *corechat.Request) (*corechat.Response, error) {
	return corechat.Collect(c.Stream(ctx, req))
}

// Stream bridges Ollama's callback stream into Core's pull sequence. Returning
// false from yield aborts the HTTP stream without surfacing a cancellation
// error to the caller. Responses after done are invalid. The terminal delta is
// yielded only after the response body ends cleanly, so tail errors cannot
// follow a successful completion.
func (c *Chat) Stream(ctx context.Context, req *corechat.Request) iter.Seq2[*corechat.ResponseDelta, error] {
	return func(yield func(*corechat.ResponseDelta, error) bool) {
		apiReq, err := c.buildProtocolRequest(req)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}

		mapper := newProtocolResponseMapper()
		consumerStopped := false
		var terminal *corechat.ResponseDelta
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
			if !consumerStopped {
				yield(nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err})
			}
			return
		}
		if terminal == nil {
			yield(nil, fmt.Errorf("ollama: stream: %w: missing terminal response", corechat.ErrInvalidResponse))
			return
		}
		yield(terminal, nil)
	}
}

func (c *Chat) buildProtocolRequest(req *corechat.Request) (*nativeChatRequest, error) {
	if c == nil || c.api == nil {
		return nil, errors.New("ollama: nil Chat")
	}
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("ollama: request: %w", err)
	}
	if req.Discovery != nil {
		return nil, fmt.Errorf("ollama: %w: native tool discovery", errors.ErrUnsupported)
	}
	return mapProtocolRequest(c.defaults, req)
}
