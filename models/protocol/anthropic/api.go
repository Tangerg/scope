package anthropic

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Tangerg/scope/httpguard"

	anthropicsdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/pagination"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/respjson"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/ssestream"
)

const (
	defaultAPIBaseURL            = "https://api.anthropic.com/"
	defaultResponseHeaderTimeout = 10 * time.Minute
)

type apiConfig struct {
	APIKey       string
	BaseURL      string
	HTTPClient   *http.Client
	Headers      http.Header
	Revision     MessagesRevision
	APIKeyScheme APIKeyScheme
	MaxRetries   *int
}

func (a apiConfig) validate() error {
	if a.MaxRetries != nil && *a.MaxRetries < 0 {
		return errors.New("anthropic: MaxRetries must not be negative")
	}
	_, err := a.endpoint()
	return err
}

func (a apiConfig) endpoint() (string, error) {
	if a.APIKey == "" {
		return "", errors.New("anthropic: APIKey is required")
	}
	baseURL := cmp.Or(a.BaseURL, defaultAPIBaseURL)
	if _, err := httpguard.ParseBaseURL(baseURL); err != nil {
		return "", fmt.Errorf("anthropic: BaseURL: %w", err)
	}
	return baseURL, nil
}

func (a apiConfig) requestOptions(ctx context.Context) ([]option.RequestOption, error) {
	baseURL, err := a.endpoint()
	if err != nil {
		return nil, err
	}
	if err = a.Revision.Validate(); err != nil {
		return nil, err
	}
	credentialHeader, credentialValue, err := a.APIKeyScheme.credential(a.APIKey)
	if err != nil {
		return nil, err
	}
	client, err := httpguard.New(ctx, httpguard.Config{HTTPClient: a.httpClient(), BaseURL: baseURL})
	if err != nil {
		return nil, err
	}
	headers := make(http.Header, len(a.Headers))
	for name, values := range a.Headers {
		key := http.CanonicalHeaderKey(name)
		switch key {
		case headerAuthorization, headerProxyAuthorization, headerXAPIKey, headerAPIKey, headerCookie, headerAnthropicVersion:
			return nil, fmt.Errorf("anthropic: header %q is owned by the credential or wire binding", key)
		}
		if _, duplicate := headers[key]; duplicate {
			return nil, fmt.Errorf("anthropic: duplicate header %q", key)
		}
		headers[key] = values
	}
	options := []option.RequestOption{
		option.WithoutEnvironmentDefaults(), option.WithBaseURL(baseURL), option.WithHTTPClient(client),
		option.WithHeader(headerAnthropicVersion, string(a.Revision)),
		option.WithHeader(credentialHeader, credentialValue),
	}
	if a.MaxRetries != nil {
		options = append(options, option.WithMaxRetries(*a.MaxRetries))
	}
	for name, values := range headers {
		if len(values) == 0 {
			options = append(options, option.WithHeaderDel(name))
			continue
		}
		for _, value := range values {
			options = append(options, option.WithHeader(name, value))
		}
	}
	return options, nil
}

// WithoutEnvironmentDefaults also omits the SDK's HTTP default. Restore its
// header deadline without timing out an otherwise healthy streaming body.
func (a apiConfig) httpClient() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	transport := http.DefaultTransport
	if standard, ok := transport.(*http.Transport); ok {
		owned := standard.Clone()
		owned.ResponseHeaderTimeout = defaultResponseHeaderTimeout
		transport = owned
	}
	return &http.Client{Transport: transport}
}

type api struct {
	client *anthropicsdk.Client
}

func newAPI(ctx context.Context, config apiConfig) (*api, error) {
	options, err := config.requestOptions(ctx)
	if err != nil {
		return nil, err
	}
	client := anthropicsdk.NewClient(options...)
	return &api{client: &client}, nil
}

func (a *api) listModels(ctx context.Context, maxModels int, maxResponseBytes int64) ([]string, error) {
	if maxModels <= 0 || maxResponseBytes <= 0 {
		return nil, errors.New("anthropic: model count and response byte limits must be positive")
	}
	const maximumPageSize = 1000
	budget, err := httpguard.NewResponseBudget(maxResponseBytes)
	if err != nil {
		return nil, err
	}
	page, err := a.client.Models.List(ctx,
		anthropicsdk.ModelListParams{Limit: anthropicsdk.Int(int64(min(maxModels, maximumPageSize)))},
		option.WithMaxRetries(0), option.WithMiddleware(budget.Apply),
	)
	var ids []string
	for {
		if err != nil {
			return nil, a.wrapError(err)
		}
		pageIDs, pageErr := modelPageIDs(page)
		if pageErr != nil {
			return nil, pageErr
		}
		if len(pageIDs) > maxModels-len(ids) {
			return nil, fmt.Errorf("anthropic: model list exceeds %d-model limit", maxModels)
		}
		ids = append(ids, pageIDs...)
		if contextErr := ctx.Err(); contextErr != nil {
			return nil, contextErr
		}
		if !page.HasMore {
			return ids, nil
		}
		if len(pageIDs) == 0 || !jsonString(page.JSON.LastID) || page.LastID == "" {
			return nil, errors.New("anthropic: incomplete model list has no next-page cursor")
		}
		if len(ids) == maxModels {
			return nil, fmt.Errorf("anthropic: incomplete model list reached %d-model limit", maxModels)
		}
		page, err = page.GetNextPage()
	}
}

// modelPageIDs admits one model list page: a data array, a boolean has_more,
// and a non-empty string ID for every model.
func modelPageIDs(page *pagination.Page[anthropicsdk.ModelInfo]) ([]string, error) {
	if page == nil || !page.JSON.Data.Valid() {
		return nil, errors.New("anthropic: model list response must contain a data array")
	}
	if !jsonBoolean(page.JSON.HasMore) {
		return nil, errors.New("anthropic: model list response must contain a boolean has_more")
	}
	ids := make([]string, len(page.Data))
	for index, model := range page.Data {
		if !jsonString(model.JSON.ID) || model.ID == "" {
			return nil, errors.New("anthropic: model list response contains an invalid model ID")
		}
		ids[index] = model.ID
	}
	return ids, nil
}

// The SDK decodes a mistyped member into its zero value, so the raw member
// decides whether the response actually carried the declared JSON type.
func jsonString(field respjson.Field) bool {
	return field.Valid() && jsontext.Value(field.Raw()).Kind() == jsontext.KindString
}

func jsonBoolean(field respjson.Field) bool {
	if !field.Valid() {
		return false
	}
	kind := jsontext.Value(field.Raw()).Kind()
	return kind == jsontext.KindTrue || kind == jsontext.KindFalse
}

// The SDK discards read errors on HTTP failures. Admit the bounded error
// envelope here and keep the response so retries still follow its status.
func messageResponse(limit option.Middleware) option.RequestOption {
	return option.WithMiddleware(func(request *http.Request, next option.MiddlewareNext) (*http.Response, error) {
		response, err := limit(request, next)
		if err != nil || response.StatusCode < http.StatusBadRequest {
			return response, err
		}
		content, readErr := io.ReadAll(response.Body)
		if err := errors.Join(readErr, response.Body.Close()); err != nil {
			response.Body = http.NoBody
			return response, fmt.Errorf("%w: read error response: %w", httpguard.NewResponseError(response.StatusCode, response.Header), err)
		}
		response.Body = io.NopCloser(bytes.NewReader(content))
		return response, nil
	})
}

func (a *api) chatCompletionStream(ctx context.Context, req anthropicsdk.MessageNewParams) *ssestream.Stream[anthropicsdk.MessageStreamEventUnion] {
	return a.client.Messages.NewStreaming(ctx, req, messageResponse(httpguard.ResponseBodyLimit(httpguard.DefaultMaxJSONResponseBytes).ApplyEventStream))
}

func (a *api) countTokens(ctx context.Context, req anthropicsdk.MessageCountTokensParams) (int64, error) {
	response, err := a.wrapResult(a.client.Messages.CountTokens(ctx, req, messageResponse(httpguard.ResponseBodyLimit(httpguard.DefaultMaxJSONResponseBytes).Apply)))
	if err != nil {
		return 0, err
	}
	if response == nil {
		return 0, errors.New("anthropic: missing input_tokens count")
	}
	count, err := strconv.ParseInt(response.JSON.InputTokens.Raw(), 10, 64)
	if err != nil || count < 0 {
		return 0, errors.New("anthropic: invalid input_tokens count")
	}
	return count, nil
}

func (*api) wrapError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*httpguard.ResponseError](err); ok {
		return err
	}
	apiErr, ok := errors.AsType[*anthropicsdk.Error](err)
	if !ok {
		return err
	}
	var header http.Header
	if apiErr.Response != nil {
		header = apiErr.Response.Header
	}
	return fmt.Errorf("%w: %w", httpguard.NewResponseError(apiErr.StatusCode, header), err)
}

func (a *api) wrapResult[T any](value *T, err error) (*T, error) {
	return value, a.wrapError(err)
}
