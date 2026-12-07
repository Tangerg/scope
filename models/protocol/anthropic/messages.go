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
)

const (
	Provider                 = "anthropic"
	protocolDefaultMaxTokens = 4096
)

// Defaults are copied during construction; callers may select the model per
// request.
type MessagesConfig struct {
	APIKey         string
	DefaultOptions corechat.Options
	BaseURL        string
	HTTPClient     *http.Client
	// MaxRetries overrides SDK retries. Nil uses the SDK default; zero sends once.
	MaxRetries *int
	// A header with no values removes the SDK's default for that name.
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

// Messages implements Anthropic's Messages protocol and is also the reusable
// protocol base for provider packages exposing a compatible endpoint.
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

// ListModels returns the model IDs visible to this binding in provider order.
// Both limits must be positive. maxResponseBytes bounds the total response bytes
// across all pages; maxModels counts advertised entries, including duplicates.
// Failure or incomplete pagination returns no IDs. The caller owns the deadline;
// discovery performs no retries and reports an HTTP failure as httpguard.ResponseError.
func (m *Messages) ListModels(ctx context.Context, maxModels int, maxResponseBytes int64) ([]string, error) {
	return m.api.listModels(ctx, maxModels, maxResponseBytes)
}

func (m *Messages) Call(ctx context.Context, req *corechat.Request) (*corechat.Response, error) {
	return corechat.Collect(m.Stream(ctx, req))
}

func (m *Messages) SupportsToolDiscovery(mode corechat.ToolDiscoveryMode) bool {
	return m != nil && m.dialect.NativeToolDiscovery && (mode == corechat.ToolDiscoveryHosted || mode == corechat.ToolDiscoveryClient)
}

// CountInputTokens calls the provider's Messages token-count endpoint with the
// same provider request projection used by Call.
func (m *Messages) CountInputTokens(ctx context.Context, req *corechat.Request) (int64, error) {
	request, err := m.buildProtocolRequest(req)
	if err != nil {
		return 0, err
	}
	countParams, err := projectMessageInputTokenCount(request.params)
	if err != nil {
		return 0, err
	}
	return m.api.countTokens(ctx, *countParams)
}

// Stream performs one streaming Messages API request and yields provider
// deltas without accumulating text or tool arguments across events.
func (m *Messages) Stream(ctx context.Context, req *corechat.Request) iter.Seq2[*corechat.ResponseDelta, error] {
	return func(yield func(*corechat.ResponseDelta, error) bool) {
		request, err := m.buildProtocolRequest(req)
		if err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
			return
		}
		stream := m.api.chatCompletionStream(ctx, *request.params)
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
			if terminal != nil {
				if !yield(terminal, nil) {
					return
				}
				terminal = response
				continue
			}
			if state.finished() {
				terminal = response
				continue
			}
			if !yield(response, nil) {
				return
			}
		}
		if streamErr := errors.Join(ctx.Err(), stream.Err(), closeStream()); streamErr != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: m.api.wrapError(streamErr)})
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
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("anthropic: request: %w", err)
	}
	params, err := mapProtocolRequest(m.defaults, req, m.dialect)
	if err != nil {
		return nil, err
	}
	return params, nil
}

// TextCounter binds text-only counting to this exact endpoint and vocabulary;
// a model selected only at request time cannot identify a text vocabulary.
func (m *Messages) TextCounter() (*TextCounter, error) {
	if m == nil || m.api == nil || m.defaults.Model == "" {
		return nil, errors.New("anthropic: text counting requires a bound model")
	}
	return &TextCounter{api: m.api, model: m.defaults.Model}, nil
}
