package perplexity

import (
	"cmp"
	"context"
	"fmt"
	"iter"
	"net/http"

	"github.com/Tangerg/scope/core/chat"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

type ResponsesConfig struct {
	APIKey         string
	DefaultOptions chat.Options
	BaseURL        string
	HTTPClient     *http.Client
	MaxRetries     *int
}

func (r ResponsesConfig) Validate() error {
	if err := r.protocol().Validate(); err != nil {
		return err
	}
	if _, err := decodeRequestOptions(r.DefaultOptions); err != nil {
		return fmt.Errorf("perplexity: DefaultOptions: %w", err)
	}
	return nil
}

func (r ResponsesConfig) protocol() openaiprotocol.ChatModelConfig {
	return openaiprotocol.ChatModelConfig{APIKey: r.APIKey, DefaultOptions: r.DefaultOptions, BaseURL: cmp.Or(r.BaseURL, BaseURL), HTTPClient: r.HTTPClient, MaxRetries: r.MaxRetries}
}

type Responses struct{ protocol *openaiprotocol.Responses }

var (
	_ chat.Model    = (*Responses)(nil)
	_ chat.Streamer = (*Responses)(nil)
)

func NewResponses(ctx context.Context, config ResponsesConfig) (*Responses, error) {
	protocol, err := openaiprotocol.NewResponses(ctx, config.protocol(), openaiprotocol.ResponsesDialect{
		Provider:                   Provider,
		PrepareRequest:             prepareRequest,
		DisableRawRequestExtension: true,
		PreserveStreamEvents:       true,
	})
	if err != nil {
		return nil, err
	}
	return &Responses{protocol: protocol}, nil
}

func (r *Responses) Call(ctx context.Context, request *chat.Request) (*chat.Response, error) {
	return r.protocol.Call(ctx, request)
}

func (r *Responses) Stream(ctx context.Context, request *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
	return r.protocol.Stream(ctx, request)
}

func (r *Responses) ListModels(ctx context.Context, maxModels int, maxResponseBytes int64) ([]string, error) {
	return r.protocol.ListModels(ctx, maxModels, maxResponseBytes)
}
