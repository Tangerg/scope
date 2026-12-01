package perplexity

import (
	"cmp"
	"context"
	"fmt"
	"iter"
	"net/http"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/protocol/openai"
)

type ResponsesConfig struct {
	APIKey         string
	DefaultOptions corechat.Options
	BaseURL        string
	HTTPClient     *http.Client
	MaxRetries     *int
}

func (r ResponsesConfig) Validate() error {
	if err := r.protocol().Validate(); err != nil {
		return err
	}
	if _, _, err := r.DefaultOptions.Extensions.Decode[RequestOptions](RequestExtensionKey); err != nil {
		return fmt.Errorf("perplexity: DefaultOptions: %w", err)
	}
	return nil
}

func (r ResponsesConfig) protocol() openai.ChatModelConfig {
	return openai.ChatModelConfig{APIKey: r.APIKey, DefaultOptions: r.DefaultOptions, BaseURL: cmp.Or(r.BaseURL, BaseURL), HTTPClient: r.HTTPClient, MaxRetries: r.MaxRetries}
}

// Responses implements Perplexity's Agent API through its officially supported
// OpenAI Responses endpoint. It exposes model discovery but no unsupported
// input-token-count capability. Core owns the explicit message history.
type Responses struct{ protocol *openai.Responses }

var (
	_ corechat.Model    = (*Responses)(nil)
	_ corechat.Streamer = (*Responses)(nil)
)

func NewResponses(ctx context.Context, config ResponsesConfig) (*Responses, error) {
	protocol, err := openai.NewResponses(ctx, config.protocol(), openai.ResponsesDialect{Provider: Provider, PrepareRequest: prepareRequest, DisableRawRequestExtension: true, PreserveStreamEvents: true})
	if err != nil {
		return nil, err
	}
	return &Responses{protocol: protocol}, nil
}

func (r *Responses) Call(ctx context.Context, request *corechat.Request) (*corechat.Response, error) {
	return r.protocol.Call(ctx, request)
}

func (r *Responses) Stream(ctx context.Context, request *corechat.Request) iter.Seq2[*corechat.ResponseDelta, error] {
	return r.protocol.Stream(ctx, request)
}

func (r *Responses) ListModels(ctx context.Context, maxModels int, maxResponseBytes int64) ([]string, error) {
	return r.protocol.ListModels(ctx, maxModels, maxResponseBytes)
}
