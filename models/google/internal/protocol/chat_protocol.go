package protocol

import (
	"context"
	"errors"
	"fmt"
	"iter"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

type ChatConfig struct {
	Provider       string
	Client         ClientConfig
	DefaultOptions chat.Options
}

func (c ChatConfig) Validate() error {
	if err := validateBinding(c.Provider, c.Client); err != nil {
		return err
	}
	if err := c.DefaultOptions.Validate(); err != nil {
		return fmt.Errorf("google: DefaultOptions: %w", err)
	}
	_, err := mapProtocolOptions(c.Provider, c.DefaultOptions)
	return err
}

var (
	_ chat.Model    = (*Chat)(nil)
	_ chat.Streamer = (*Chat)(nil)
)

type Chat struct {
	client   *GenerationClient
	defaults chat.Options
	provider string
}

func NewChat(ctx context.Context, config ChatConfig) (*Chat, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	client, err := NewGenerationClient(ctx, config.Client, chat.ErrInvalidResponse)
	if err != nil {
		return nil, err
	}
	return &Chat{client: client, defaults: config.DefaultOptions.Clone(), provider: config.Provider}, nil
}

func (c *Chat) Call(ctx context.Context, req *chat.Request) (*chat.Response, error) {
	return chat.Collect(c.Stream(ctx, req))
}

func (c *Chat) Stream(ctx context.Context, req *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
	return func(yield func(*chat.ResponseDelta, error) bool) {
		modelName, contents, config, err := c.buildProtocolRequest(req)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}
		mapper := newProtocolResponseMapper(c.provider)
		var terminal *chat.ResponseDelta
		for response, streamErr := range c.client.GenerateContentStream(ctx, modelName, contents, config) {
			if streamErr != nil {
				yield(nil, mapper.generation.failure(streamErr))
				return
			}
			mapped, mapErr := mapper.mapDelta(modelName, response)
			if mapErr != nil {
				yield(nil, mapErr)
				return
			}
			if mapper.finished() {
				mapped, terminal = terminal, mapped
			}
			if mapped != nil && !yield(mapped, nil) {
				return
			}
		}
		terminal, err = mapper.complete(terminal)
		if err != nil {
			yield(nil, err)
			return
		}
		yield(terminal, nil)
	}
}

func (c *Chat) buildProtocolRequest(req *chat.Request) (string, []*genai.Content, *genai.GenerateContentConfig, error) {
	if c == nil || c.client == nil {
		return "", nil, nil, errors.New("google: nil Chat")
	}
	return mapProtocolRequest(c.provider, c.defaults, req)
}
