package typesafe

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	sdktypesafe "github.com/Tangerg/typesafe-sdk-go"

	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/httpguard"
)

type DecisionModelConfig struct {
	APIKey         string
	BaseURL        string
	HTTPClient     *http.Client
	DefaultOptions decision.Options
	// Zero selects the default of the SDK.
	Timeout time.Duration
}

func (d DecisionModelConfig) Validate() error {
	if strings.TrimSpace(d.APIKey) == "" {
		return fmt.Errorf("%w: TypeSafe requires an API key", decision.ErrInvalidOptions)
	}
	if d.Timeout < 0 {
		return fmt.Errorf("%w: TypeSafe timeout must not be negative", decision.ErrInvalidOptions)
	}
	if err := d.DefaultOptions.Validate(); err != nil {
		return err
	}
	if _, err := httpguard.ParseBaseURL(cmp.Or(d.BaseURL, sdktypesafe.DefaultBaseURL)); err != nil {
		return fmt.Errorf("%w: %w", decision.ErrInvalidOptions, err)
	}
	return nil
}

type DecisionModel struct {
	options  sdktypesafe.ClientOptions
	defaults decision.Options
}

var _ decision.Model = (*DecisionModel)(nil)

func NewDecisionModel(ctx context.Context, config DecisionModelConfig) (*DecisionModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	defaults := decision.Options{Model: cmp.Or(config.DefaultOptions.Model, sdktypesafe.DefaultModel)}
	baseURL := cmp.Or(config.BaseURL, sdktypesafe.DefaultBaseURL)
	client, err := httpguard.New(ctx, httpguard.Config{HTTPClient: config.HTTPClient, BaseURL: baseURL, RejectRedirects: true})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", decision.ErrInvalidOptions, err)
	}
	// The SDK reads an empty option from the environment.
	options := sdktypesafe.ClientOptions{
		APIKey: config.APIKey, BaseURL: baseURL, DefaultModel: defaults.Model,
		HTTPClient: client, Timeout: config.Timeout, Retry: &sdktypesafe.RetryPolicy{},
		Logger: slog.New(slog.DiscardHandler),
	}
	if _, err := sdktypesafe.NewClient(&options); err != nil {
		return nil, fmt.Errorf("%w: %w", decision.ErrInvalidOptions, err)
	}
	return &DecisionModel{options: options, defaults: defaults}, nil
}

func (d *DecisionModel) Call(ctx context.Context, request decision.Request) (*decision.Response, error) {
	if d == nil || d.options.HTTPClient == nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: fmt.Errorf("%w: nil TypeSafe decision model", decision.ErrInvalidOptions)}
	}
	request, err := request.Resolve(d.defaults)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	nativeResponse, err := d.systemOne(ctx, systemOneRequest(request))
	if err != nil {
		return nil, invocation.FailureOf(err)
	}
	response, err := systemOneResponse(nativeResponse, request)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	return response, nil
}

// The SDK has no middleware, so each call has a client that records its
// attempts.
func (d *DecisionModel) systemOne(ctx context.Context, request *sdktypesafe.SystemOneRequest) (*sdktypesafe.SystemOneResult, error) {
	var attempts httpguard.Attempts
	httpClient := *d.options.HTTPClient
	httpClient.Transport = recordingTransport{next: httpClient.Transport, attempts: &attempts}
	options := d.options
	options.HTTPClient = &httpClient
	client, err := sdktypesafe.NewClient(&options)
	if err != nil {
		return nil, &httpguard.RequestError{Err: err}
	}
	result, err := client.SystemOne(ctx, request, nil)
	if err != nil {
		return nil, attempts.Wrap(sdkCallError(err, len(attempts) > 0))
	}
	return result, nil
}

type recordingTransport struct {
	next     http.RoundTripper
	attempts *httpguard.Attempts
}

func (r recordingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return httpguard.ResponseBodyLimit(httpguard.DefaultMaxJSONResponseBytes).Apply(request, func(request *http.Request) (*http.Response, error) {
		return r.attempts.Apply(request, r.next.RoundTrip)
	})
}

func sdkCallError(err error, sent bool) error {
	if _, ok := errors.AsType[*sdktypesafe.APIError](err); ok {
		return &sdkFailure{summary: errRequestRejected, cause: err}
	}
	if _, ok := errors.AsType[*sdktypesafe.ConnectionError](err); ok || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if !sent {
		return fmt.Errorf("%w: %w", decision.ErrInvalidRequest, err)
	}
	return &sdkFailure{summary: decision.ErrInvalidResponse, cause: err}
}

var errRequestRejected = errors.New("typesafe: request rejected")

// The SDK puts the start of a response body into its error text.
type sdkFailure struct {
	summary error
	cause   error
}

func (s *sdkFailure) Error() string   { return s.summary.Error() }
func (s *sdkFailure) Unwrap() []error { return []error{s.summary, s.cause} }
