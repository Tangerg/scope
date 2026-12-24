package anthropic

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"strings"
	"sync"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/httpguard"
)

const (
	Provider                 = "anthropic"
	protocolDefaultMaxTokens = 4096
)

type MessagesConfig struct {
	APIKey         string
	DefaultOptions corechat.Options
	BaseURL        string
	HTTPClient     *http.Client
	// Nil selects the default of the SDK, and zero sends every request once.
	MaxRetries *int
	// A name without values removes the SDK's default header.
	Headers http.Header
}

func (m MessagesConfig) api() apiConfig {
	return apiConfig{APIKey: m.APIKey, BaseURL: m.BaseURL, HTTPClient: m.HTTPClient, Headers: m.Headers, MaxRetries: m.MaxRetries}
}

func (m MessagesConfig) Validate() error {
	if err := m.api().validate(); err != nil {
		return err
	}
	if err := m.DefaultOptions.Validate(); err != nil {
		return fmt.Errorf("anthropic: DefaultOptions: %w", err)
	}
	return nil
}

var (
	_ corechat.Model    = (*Messages)(nil)
	_ corechat.Streamer = (*Messages)(nil)
)

// Messages calls the Messages API of Anthropic or of a compatible provider.
type Messages struct {
	api      *api
	defaults corechat.Options
	dialect  Dialect
}

func NewMessages(ctx context.Context, config MessagesConfig, dialect Dialect) (*Messages, error) {
	if dialect.Provider != Provider && config.BaseURL == "" {
		return nil, errors.New("anthropic protocol: a compatible binding requires an explicit endpoint")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if dialect.Provider == "" || strings.TrimSpace(dialect.Provider) != dialect.Provider || strings.Contains(dialect.Provider, "/") {
		return nil, errors.New("anthropic: dialect provider is required, must not contain '/', and must not have surrounding whitespace")
	}
	if err := dialect.validateOptions(config.DefaultOptions); err != nil {
		return nil, err
	}
	binding := config.api()
	binding.Revision = dialect.Revision
	binding.APIKeyScheme = dialect.APIKeyScheme
	api, err := newAPI(ctx, binding)
	if err != nil {
		return nil, err
	}
	return &Messages{
		api:      api,
		defaults: config.DefaultOptions.Clone(),
		dialect:  dialect,
	}, nil
}

// ListModels returns the model IDs that the credential can see, in the order of
// the provider. maxModels limits the entries, duplicates included, and
// maxResponseBytes all pages together. Both must be positive. A response with a
// failure status is an [httpguard.ResponseError]. No request is sent again, and
// an error leaves no partial list.
func (m *Messages) ListModels(ctx context.Context, maxModels int, maxResponseBytes int64) ([]string, error) {
	return m.api.listModels(ctx, maxModels, maxResponseBytes)
}

func (m *Messages) Call(ctx context.Context, req *corechat.Request) (*corechat.Response, error) {
	return corechat.Collect(m.Stream(ctx, req))
}

func (m *Messages) SupportsToolDiscovery(mode corechat.ToolDiscoveryMode) bool {
	return m != nil && m.dialect.NativeToolDiscovery && (mode == corechat.ToolDiscoveryHosted || mode == corechat.ToolDiscoveryClient)
}

// CountInputTokens asks the provider how many input tokens req has.
func (m *Messages) CountInputTokens(ctx context.Context, req *corechat.Request) (int64, error) {
	request, err := m.buildProtocolRequest(req)
	if err != nil {
		return 0, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	countParams, err := projectMessageInputTokenCount(request.params)
	if err != nil {
		return 0, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	return m.api.countTokens(ctx, *countParams)
}

func (m *Messages) Stream(ctx context.Context, req *corechat.Request) iter.Seq2[*corechat.ResponseDelta, error] {
	return func(yield func(*corechat.ResponseDelta, error) bool) {
		request, err := m.buildProtocolRequest(req)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}
		var attempts httpguard.Attempts
		stream := m.api.chatCompletionStream(ctx, *request.params, &attempts)
		closeStream := sync.OnceValue(stream.Close)
		defer func() { _ = closeStream() }()

		state := newProtocolStreamState(m.dialect.Provider, request.documents)
		state.discovery = request.discovery
		var terminal *corechat.ResponseDelta
		for stream.Next() {
			event := stream.Current()
			response, mapErr := state.mapEvent(event)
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
		if streamErr := errors.Join(ctx.Err(), stream.Err(), closeStream()); streamErr != nil {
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

func (m *Messages) buildProtocolRequest(req *corechat.Request) (*protocolRequest, error) {
	if m == nil || m.api == nil {
		return nil, errors.New("anthropic: nil Messages")
	}
	return mapProtocolRequest(m.defaults, req, m.dialect)
}

// TextCounter counts with the default model, which must be set.
func (m *Messages) TextCounter() (*TextCounter, error) {
	if m == nil || m.api == nil || m.defaults.Model == "" {
		return nil, errors.New("anthropic: text counting requires a bound model")
	}
	return &TextCounter{api: m.api, model: m.defaults.Model}, nil
}
