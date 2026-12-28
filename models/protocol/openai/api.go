package openai

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/moderation"
	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/httpguard"

	sdkopenai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"
	"github.com/openai/openai-go/v4/responses"
)

const (
	defaultAPIBaseURL = "https://api.openai.com/v1/"
	// The SDK sets this timeout only in its own default HTTP client.
	defaultResponseHeaderTimeout = 10 * time.Minute

	responseLimit = httpguard.ResponseBodyLimit(httpguard.DefaultMaxJSONResponseBytes)
)

type apiConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
	Headers    http.Header
	MaxRetries *int
}

func requireBindingEndpoint(provider, endpoint string) error {
	if provider != Provider && endpoint == "" {
		return errors.New("openai protocol: a compatible binding requires an explicit endpoint")
	}
	return nil
}

func validateBinding(provider string, config apiConfig) error {
	if err := requireBindingEndpoint(provider, config.BaseURL); err != nil {
		return err
	}
	if err := metadata.ValidateExtensionNamespace(provider); err != nil {
		return fmt.Errorf("openai: Provider: %w", err)
	}
	if _, _, err := config.admit(); err != nil {
		return err
	}
	return nil
}

func (a apiConfig) admit() (httpguard.Endpoint, http.Header, error) {
	if a.APIKey == "" {
		return httpguard.Endpoint{}, nil, errors.New("openai: APIKey is required")
	}
	if a.MaxRetries != nil && *a.MaxRetries < 0 {
		return httpguard.Endpoint{}, nil, errors.New("openai: MaxRetries must not be negative")
	}
	endpoint, err := httpguard.ParseBaseURL(cmp.Or(a.BaseURL, defaultAPIBaseURL))
	if err != nil {
		return httpguard.Endpoint{}, nil, fmt.Errorf("openai: BaseURL: %w", err)
	}
	headers, err := httpguard.CallerHeaders(a.Headers)
	if err != nil {
		return httpguard.Endpoint{}, nil, fmt.Errorf("openai: Headers: %w", err)
	}
	return endpoint, headers, nil
}

func (a apiConfig) requestOptions(ctx context.Context) ([]option.RequestOption, error) {
	endpoint, headers, err := a.admit()
	if err != nil {
		return nil, err
	}
	baseURL := endpoint.String()
	client, err := httpguard.New(ctx, httpguard.Config{HTTPClient: a.HTTPClient, BaseURL: baseURL, ResponseHeaderTimeout: defaultResponseHeaderTimeout})
	if err != nil {
		return nil, err
	}
	options := []option.RequestOption{option.WithAPIKey(a.APIKey)}
	options = append(options, option.WithBaseURL(baseURL), option.WithHTTPClient(client))
	if !endpoint.Secure() {
		// The SDK allows plain HTTP only over a direct connection to a loopback
		// address.
		options = append(options, option.WithUnsafeAllowHTTP())
	}
	if a.MaxRetries != nil {
		options = append(options, option.WithMaxRetries(*a.MaxRetries))
	}
	for name, values := range headers {
		options = append(options, option.WithHeaderDel(name))
		for _, value := range values {
			options = append(options, option.WithHeaderAdd(name, value))
		}
	}
	return options, nil
}

type api struct {
	chat        sdkopenai.ChatCompletionService
	responses   responses.ResponseService
	embeddings  sdkopenai.EmbeddingService
	images      sdkopenai.ImageService
	moderations sdkopenai.ModerationService
	audio       sdkopenai.AudioService
	models      sdkopenai.ModelService
}

func newAPI(ctx context.Context, config apiConfig) (*api, error) {
	options, err := config.requestOptions(ctx)
	if err != nil {
		return nil, err
	}
	// openai.NewClient would add options from the environment.
	return &api{
		chat: sdkopenai.NewChatCompletionService(options...), responses: responses.NewResponseService(options...),
		embeddings: sdkopenai.NewEmbeddingService(options...), images: sdkopenai.NewImageService(options...),
		moderations: sdkopenai.NewModerationService(options...), audio: sdkopenai.NewAudioService(options...),
		models: sdkopenai.NewModelService(options...),
	}, nil
}

func (a *api) listModels(ctx context.Context, maxModels int, maxResponseBytes int64) ([]string, error) {
	if maxModels <= 0 || maxResponseBytes <= 0 {
		return nil, errors.New("openai: model count and response byte limits must be positive")
	}
	budget, err := httpguard.NewResponseBudget(maxResponseBytes)
	if err != nil {
		return nil, err
	}
	var attempts httpguard.Attempts
	page, err := a.models.List(ctx, option.WithMaxRetries(0), option.WithMiddleware(budget.Apply, attempts.Apply))
	if err != nil {
		return nil, attempts.Wrap(err)
	}
	if page == nil || !page.JSON.Data.Valid() {
		return nil, errors.New("openai: model list response must contain a data array")
	}
	if field, exists := page.JSON.ExtraFields["has_more"]; exists && !falseJSON([]byte(field.Raw())) {
		return nil, errors.New("openai: model list response declares unsupported pagination")
	}
	if len(page.Data) > maxModels {
		return nil, fmt.Errorf("openai: model list exceeds %d-model limit", maxModels)
	}
	ids := make([]string, 0, len(page.Data))
	for _, model := range page.Data {
		if !model.JSON.ID.Valid() || jsontext.Value(model.JSON.ID.Raw()).Kind() != jsontext.KindString || model.ID == "" {
			return nil, errors.New("openai: model list response contains an invalid model ID")
		}
		ids = append(ids, model.ID)
	}
	if contextErr := ctx.Err(); contextErr != nil {
		return nil, contextErr
	}
	return ids, nil
}

func (a *api) chatCompletionStream(ctx context.Context, req sdkopenai.ChatCompletionNewParams, attempts *httpguard.Attempts) *ssestream.Stream[sdkopenai.ChatCompletionChunk] {
	return a.chat.NewStreaming(ctx, req, option.WithMiddleware(responseLimit.ApplyEventStream, attempts.Apply))
}

func (a *api) responseNewStream(ctx context.Context, req responses.ResponseNewParams, attempts *httpguard.Attempts) *ssestream.Stream[responses.ResponseStreamEventUnion] {
	return a.responses.NewStreaming(ctx, req, option.WithMiddleware(responseLimit.ApplyEventStream, attempts.Apply))
}

// The SDK stops at every error member, but null reports no error, and an error
// after the end of the answer contradicts it.
func streamFailure(attempts httpguard.Attempts, err error, answered bool) error {
	var event struct {
		Error jsontext.Value `json:"error"`
	}
	if stated, ok := errors.AsType[*ssestream.StreamError](err); ok && !answered &&
		jsonv2.Unmarshal(stated.Event.Data, &event) == nil && event.Error.Kind() != jsontext.KindNull {
		return invocation.FailureOf(attempts.ResponseError(err))
	}
	return invocation.FailureOf(attempts.Wrap(err))
}

type inputTokenCountResponse struct {
	InputTokens *int64 `json:"input_tokens"`
}

func (a *api) responseInputTokensCount(ctx context.Context, req responses.InputTokenCountParams) (int64, error) {
	response, err := a.exchange[inputTokenCountResponse](chat.ErrInvalidResponse, func(options ...option.RequestOption) error {
		_, err := a.responses.InputTokens.Count(ctx, req, options...)
		return err
	})
	if err != nil {
		return 0, err
	}
	if response.InputTokens == nil || *response.InputTokens < 0 {
		return 0, fmt.Errorf("%w: openai: token count requires nonnegative input_tokens", chat.ErrInvalidResponse)
	}
	return *response.InputTokens, nil
}

func (a *api) embedding(ctx context.Context, req sdkopenai.EmbeddingNewParams) (*embeddingResponse, error) {
	return a.exchange[embeddingResponse](embedding.ErrInvalidResponse, func(options ...option.RequestOption) error {
		_, err := a.embeddings.New(ctx, req, options...)
		return err
	})
}

func (a *api) image(ctx context.Context, req sdkopenai.ImageGenerateParams) (*imageResponse, error) {
	return a.exchange[imageResponse](image.ErrInvalidResponse, func(options ...option.RequestOption) error {
		_, err := a.images.Generate(ctx, req, options...)
		return err
	})
}

func (a *api) moderation(ctx context.Context, req sdkopenai.ModerationNewParams) (*moderationResponse, error) {
	return a.exchange[moderationResponse](moderation.ErrInvalidResponse, func(options ...option.RequestOption) error {
		_, err := a.moderations.New(ctx, req, options...)
		return err
	})
}

func (a *api) speech(ctx context.Context, req sdkopenai.AudioSpeechNewParams) (*http.Response, error) {
	var attempts httpguard.Attempts
	response, err := a.audio.Speech.New(ctx, req, option.WithMiddleware(responseLimit.ApplyErrors, attempts.Apply))
	return response, attempts.Wrap(err)
}

func (a *api) transcription(ctx context.Context, form *audioForm) (*transcriptionResponse, error) {
	return a.audioText(ctx, "audio/transcriptions", form)
}

func (a *api) translation(ctx context.Context, form *audioForm) (*transcriptionResponse, error) {
	return a.audioText(ctx, "audio/translations", form)
}

func (a *api) audioText(ctx context.Context, path string, form *audioForm) (*transcriptionResponse, error) {
	client := sdkopenai.Client{Options: a.audio.Options}
	return a.exchange[transcriptionResponse](transcription.ErrInvalidResponse, func(options ...option.RequestOption) error {
		return client.Post(ctx, path, form, nil, options...)
	})
}

// The SDK's decoder coerces scalars and reports a malformed body like a failed
// transport.
func (a *api) exchange[T any](invalid error, send func(options ...option.RequestOption) error) (*T, error) {
	var body []byte
	var attempts httpguard.Attempts
	err := send(option.WithResponseBodyInto(&body), option.WithMiddleware(responseLimit.Apply, attempts.Apply))
	if err != nil {
		return nil, attempts.Wrap(err)
	}
	var response *T
	if err := jsonv2.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("%w: openai: decode response: %w", invalid, err)
	}
	if response == nil {
		return nil, fmt.Errorf("%w: openai: response is null", invalid)
	}
	return response, nil
}
