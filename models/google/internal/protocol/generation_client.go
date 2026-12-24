package protocol

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/Tangerg/sse"
	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/httpguard"
)

const (
	maxGenerationEventBytes = 256 << 20
	headerGoogleAPIKey      = "X-Goog-Api-Key"
)

type GenerationClient struct {
	config  genai.ClientConfig
	invalid error
}

// NewGenerationClient returns a client whose decoding errors wrap invalid.
func NewGenerationClient(ctx context.Context, config ClientConfig, invalid error) (*GenerationClient, error) {
	resolved, err := config.resolve(ctx)
	if err != nil {
		return nil, err
	}
	return &GenerationClient{config: resolved, invalid: invalid}, nil
}

func (g *GenerationClient) GenerateContent(ctx context.Context, model string, contents []*genai.Content, config *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error) {
	response, cancel, err := g.request(ctx, model, contents, config, false)
	if err != nil {
		return nil, err
	}
	defer cancel()
	closeBody := sync.OnceValue(response.Body.Close)
	defer func() { _ = closeBody() }()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxGenerationEventBytes+1))
	if completionErr := errors.Join(ctx.Err(), err, closeBody()); completionErr != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: completionErr}
	}
	if len(raw) > maxGenerationEventBytes {
		return nil, fmt.Errorf("%w: google: response exceeds byte limit", g.invalid)
	}
	generation, err := g.decode(raw)
	if err != nil {
		return nil, responseFailure(response.Header, err)
	}
	return generation, nil
}

func (g *GenerationClient) GenerateContentStream(ctx context.Context, model string, contents []*genai.Content, config *genai.GenerateContentConfig) iter.Seq2[*genai.GenerateContentResponse, error] {
	return func(yield func(*genai.GenerateContentResponse, error) bool) {
		response, cancel, err := g.request(ctx, model, contents, config, true)
		if err != nil {
			yield(nil, err)
			return
		}
		defer cancel()
		closeBody := sync.OnceValue(response.Body.Close)
		defer func() { _ = closeBody() }()
		events := sse.NewReader(&generationStreamBody{reader: response.Body, client: g, lineStart: true})
		events.MaxLineBytes = maxGenerationEventBytes
		events.MaxEventBytes = maxGenerationEventBytes
		for event, eventErr := range events.Messages() {
			if eventErr != nil {
				yield(nil, responseFailure(response.Header, errors.Join(ctx.Err(), eventErr, closeBody())))
				return
			}
			chunk, decodeErr := g.decode(event.Data)
			if decodeErr != nil {
				yield(nil, responseFailure(response.Header, errors.Join(ctx.Err(), decodeErr, closeBody())))
				return
			}
			if !yield(chunk, nil) {
				return
			}
		}
		if err := errors.Join(ctx.Err(), closeBody()); err != nil {
			yield(nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err})
		}
	}
}

// Google can state in a successful response that the call failed.
func responseFailure(header http.Header, err error) error {
	if stated, ok := errors.AsType[genai.APIError](err); ok {
		return invocation.FailureOf(httpguard.NewResponseError(stated.Code, header, err))
	}
	return &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
}

func (g *GenerationClient) request(ctx context.Context, model string, contents []*genai.Content, config *genai.GenerateContentConfig, streaming bool) (*http.Response, context.CancelFunc, error) {
	httpRequest, timeout, err := g.prepare(ctx, model, contents, config, streaming)
	if err != nil {
		return nil, nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	cancel := context.CancelFunc(func() {})
	if timeout != nil && *timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, *timeout)
	}
	var attempts httpguard.Attempts
	// The SDK has canceled the context of the request that it built.
	response, err := attempts.Apply(httpRequest.WithContext(ctx), g.config.HTTPClient.Do)
	if err != nil {
		cancel()
		return nil, nil, invocation.FailureOf(attempts.Wrap(err))
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		defer response.Body.Close()
		defer cancel()
		var envelope struct {
			Error genai.APIError `json:"error"`
		}
		if decodeErr := jsonv2.UnmarshalRead(io.LimitReader(response.Body, maxGenerationEventBytes), &envelope); decodeErr != nil {
			return nil, nil, invocation.FailureOf(attempts.ResponseError(decodeErr))
		}
		return nil, nil, invocation.FailureOf(attempts.ResponseError(envelope.Error))
	}
	return response, cancel, nil
}

func (g *GenerationClient) prepare(ctx context.Context, model string, contents []*genai.Content, config *genai.GenerateContentConfig, streaming bool) (*http.Request, *time.Duration, error) {
	if config == nil {
		config = &genai.GenerateContentConfig{}
	}
	if config.AutomaticContinuation != nil && *config.AutomaticContinuation {
		return nil, nil, errors.New("google: automatic continuation is unsupported; each call owns one native generation")
	}
	if err := validateGenerationHTTPOptions(config.HTTPOptions); err != nil {
		return nil, nil, err
	}
	headers, err := g.requestHeaders(config.HTTPOptions)
	if err != nil {
		return nil, nil, err
	}
	options := genai.HTTPOptions{Headers: headers}
	if config.HTTPOptions != nil {
		options.Timeout = config.HTTPOptions.Timeout
	}
	requestConfig := *config
	requestConfig.HTTPOptions = &options
	preparation := generationRequest{contents: contents, config: &requestConfig}
	httpRequest, err := preparation.prepare(ctx, g.config, model, streaming)
	return httpRequest, options.Timeout, err
}

func (g *GenerationClient) requestHeaders(options *genai.HTTPOptions) (http.Header, error) {
	headers := make(http.Header)
	if options != nil {
		admitted, err := httpguard.CallerHeaders(options.Headers, headerGoogleAPIKey)
		if err != nil {
			return nil, fmt.Errorf("google: request headers: %w", err)
		}
		headers = admitted
	}
	for name, values := range g.config.HTTPOptions.Headers {
		key := http.CanonicalHeaderKey(name)
		if _, replaced := headers[key]; !replaced {
			headers[key] = slices.Clone(values)
		}
	}
	return headers, nil
}

func (g *GenerationClient) decode(raw []byte) (*genai.GenerateContentResponse, error) {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: google: response must be an object", g.invalid)
	}
	var wire struct {
		generationResponse
		Error *genai.APIError `json:"error"`
	}
	unmarshalers := []*jsonv2.Unmarshalers{
		generationNumbers,
		jsonv2.UnmarshalFromFunc(unmarshalGenerationPart),
	}
	if g.config.Backend == genai.BackendGeminiAPI {
		unmarshalers = append(unmarshalers, jsonv2.UnmarshalFromFunc(func(decoder *jsontext.Decoder, target *genai.CitationMetadata) error {
			var native struct {
				Sources []*genai.Citation `json:"citationSources"`
			}
			if err := jsonv2.UnmarshalDecode(decoder, &native); err != nil {
				return err
			}
			target.Citations = native.Sources
			return nil
		}))
	}
	if err := jsonv2.Unmarshal(raw, &wire, jsonv2.WithUnmarshalers(jsonv2.JoinUnmarshalers(unmarshalers...))); err != nil {
		return nil, fmt.Errorf("%w: google: decode response: %w", g.invalid, err)
	}
	if wire.Error != nil {
		return nil, *wire.Error
	}
	if err := validateGenerationObjects(reflect.ValueOf(wire.generationResponse)); err != nil {
		return nil, fmt.Errorf("%w: google: decode response: %w", g.invalid, err)
	}
	native, err := WithoutInlineData(raw, inlineDataHolder)
	if err != nil {
		return nil, fmt.Errorf("%w: google: native response: %w", g.invalid, err)
	}
	wire.SDKHTTPResponse = &genai.HTTPResponse{Body: string(native)}
	response := genai.GenerateContentResponse(wire.generationResponse)
	return &response, nil
}

// The UnmarshalJSON of [genai.GenerateContentResponse] ignores the unmarshalers
// of encoding/json/v2.
type generationResponse genai.GenerateContentResponse

func validateGenerationObjects(value reflect.Value) error {
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return nil
		}
		return validateGenerationObjects(value.Elem())
	}
	switch value.Kind() {
	case reflect.Struct:
		for index := range value.NumField() {
			if !value.Field(index).CanInterface() {
				continue
			}
			if err := validateGenerationObjects(value.Field(index)); err != nil {
				return fmt.Errorf("%s: %w", value.Type().Field(index).Name, err)
			}
		}
	case reflect.Slice, reflect.Array:
		elementType := value.Type().Elem()
		switch elementType.Kind() {
		case reflect.Pointer, reflect.Struct, reflect.Slice, reflect.Array:
		default:
			return nil
		}
		objectPointers := elementType.Kind() == reflect.Pointer && elementType.Elem().Kind() == reflect.Struct
		for index := range value.Len() {
			element := value.Index(index)
			if objectPointers && element.IsNil() {
				return fmt.Errorf("google: null generation object at index %d", index)
			}
			if err := validateGenerationObjects(element); err != nil {
				return err
			}
		}
	}
	return nil
}
