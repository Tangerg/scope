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

	sdk "github.com/Tangerg/typesafe-sdk-go"

	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/httpguard"
)

type DecisionModelConfig struct {
	APIKey         string
	BaseURL        string
	HTTPClient     *http.Client
	DefaultOptions decision.Options
	// Timeout configures the SDK's single attempt. Zero uses the SDK default.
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
	if _, err := httpguard.ParseBaseURL(cmp.Or(d.BaseURL, sdk.DefaultBaseURL)); err != nil {
		return fmt.Errorf("%w: %w", decision.ErrInvalidOptions, err)
	}
	return nil
}

type DecisionModel struct {
	client   *sdk.Client
	defaults decision.Options
}

var _ decision.Model = (*DecisionModel)(nil)

func NewDecisionModel(ctx context.Context, config DecisionModelConfig) (*DecisionModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	defaults := decision.Options{Model: cmp.Or(config.DefaultOptions.Model, sdk.DefaultModel)}
	baseURL := cmp.Or(config.BaseURL, sdk.DefaultBaseURL)
	client, err := httpguard.New(ctx, httpguard.Config{HTTPClient: config.HTTPClient, BaseURL: baseURL, RejectRedirects: true})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", decision.ErrInvalidOptions, err)
	}
	client.Transport = boundedTransport{next: client.Transport}
	// An explicit SDK default keeps ambient environment settings out of the binding.
	native, err := sdk.NewClient(&sdk.ClientOptions{
		APIKey: config.APIKey, BaseURL: baseURL, DefaultModel: defaults.Model,
		HTTPClient: client, Timeout: config.Timeout, Retry: &sdk.RetryPolicy{},
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", decision.ErrInvalidOptions, err)
	}
	return &DecisionModel{client: native, defaults: defaults}, nil
}

func (d *DecisionModel) Call(ctx context.Context, request decision.Request) (*decision.Response, error) {
	if d == nil || d.client == nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: fmt.Errorf("%w: nil TypeSafe decision model", decision.ErrInvalidOptions)}
	}
	request, err := request.Resolve(d.defaults)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	if contextErr := ctx.Err(); contextErr != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: contextErr}
	}
	// SDK validation runs during encoding. The synchronous transport owns
	// the evidence that an attempt began, regardless of the error returned.
	var dispatched bool
	ctx = context.WithValue(ctx, dispatchKey{}, &dispatched)
	nativeResponse, err := d.client.SystemOne(ctx, systemOneRequest(request), nil)
	if err != nil {
		if dispatched {
			return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: sdkCallError(err)}
		}
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("%w: %w", decision.ErrInvalidRequest, err)
		}
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	response, err := systemOneResponse(nativeResponse, request)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	return response, nil
}

type dispatchKey struct{}

type boundedTransport struct {
	next http.RoundTripper
}

func (b boundedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	dispatched := request.Context().Value(dispatchKey{}).(*bool)
	*dispatched = true
	return httpguard.ResponseBodyLimit(httpguard.DefaultMaxJSONResponseBytes).Apply(request, b.next.RoundTrip)
}

func sdkCallError(err error) error {
	if rejected, ok := errors.AsType[*sdk.APIError](err); ok {
		return &sdkFailure{summary: httpguard.NewResponseError(rejected.Status, rejected.Header), cause: err}
	}
	if _, ok := errors.AsType[*sdk.ConnectionError](err); ok || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &sdkFailure{summary: decision.ErrInvalidResponse, cause: err}
}

// The SDK may include the provider's body in errors. Keep that diagnostic
// inspectable without including it in the default failure message.
type sdkFailure struct {
	summary error
	cause   error
}

func (s *sdkFailure) Error() string   { return s.summary.Error() }
func (s *sdkFailure) Unwrap() []error { return []error{s.summary, s.cause} }
