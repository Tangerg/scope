package vertexai

import (
	"context"
	"errors"
	"iter"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/google/internal/protocol"
)

type ChatConfig struct {
	Client         ClientConfig
	DefaultOptions chat.Options
}

func (c ChatConfig) Validate() error {
	return c.protocol().Validate()
}

func (c ChatConfig) protocol() protocol.ChatConfig {
	return protocol.ChatConfig{
		Provider:       Provider,
		Client:         c.Client.protocol(),
		DefaultOptions: c.DefaultOptions,
	}
}

var (
	_ chat.Model    = (*Chat)(nil)
	_ chat.Streamer = (*Chat)(nil)
)

type Chat protocol.Chat

func NewChat(ctx context.Context, config ChatConfig) (*Chat, error) {
	adapter, err := protocol.NewChat(ctx, config.protocol())
	if err != nil {
		return nil, err
	}
	return (*Chat)(adapter), nil
}

func (c *Chat) Call(ctx context.Context, req *chat.Request) (*chat.Response, error) {
	if c == nil {
		return nil, errors.New("vertexai: nil Chat")
	}
	return (*protocol.Chat)(c).Call(ctx, req)
}

func (c *Chat) Stream(ctx context.Context, req *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
	if c == nil {
		return func(yield func(*chat.ResponseDelta, error) bool) { yield(nil, errors.New("vertexai: nil Chat")) }
	}
	return (*protocol.Chat)(c).Stream(ctx, req)
}
