package ollama

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/httpguard"
)

const (
	maxNativeStreamFrameBytes = 8 << 20
	maxNativeResponseBytes    = 64 << 20
	maxNativeErrorBytes       = 64 << 10
)

type apiConfig struct {
	BaseURL string

	HTTPClient *http.Client
}

type api struct {
	baseURL    *url.URL
	httpClient *http.Client
}

func newAPI(ctx context.Context, config apiConfig) (*api, error) {
	u, err := url.Parse(cmp.Or(config.BaseURL, DefaultBaseURL))
	if err != nil {
		return nil, errors.New("ollama: BaseURL must be a valid URL")
	}

	httpClient, err := httpguard.New(ctx, httpguard.Config{HTTPClient: config.HTTPClient, BaseURL: u.String()})
	if err != nil {
		return nil, err
	}

	return &api{baseURL: u, httpClient: httpClient}, nil
}

func (a *api) chat(ctx context.Context, req nativeChatRequest, fn func(nativeChatResponse) error) error {
	response, err := a.request(ctx, "/api/chat", req, "application/x-ndjson")
	if err != nil {
		return err
	}
	failure, err := readChat(response.Body, fn)
	closeErr := response.Body.Close()
	if failure != nil {
		return httpguard.NewResponseError(response.StatusCode, response.Header, failure)
	}
	if err = errors.Join(err, closeErr, ctx.Err()); err != nil {
		return &httpguard.TransportError{Err: err}
	}
	return nil
}

// Without streaming Ollama answers with one line of the same format.
func readChat(body io.Reader, fn func(nativeChatResponse) error) (failure, err error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), maxNativeStreamFrameBytes+2)
	for scanner.Scan() {
		raw := scanner.Bytes()
		if len(raw) > maxNativeStreamFrameBytes {
			return nil, fmt.Errorf("ollama: native stream frame exceeds %d bytes", maxNativeStreamFrameBytes)
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var frame nativeChatResponse
		if err := jsonv2.Unmarshal(raw, &frame); err != nil {
			return nil, fmt.Errorf("%w: ollama: decode native chat stream: %w", corechat.ErrInvalidResponse, err)
		}
		if frame.Error != "" {
			return fmt.Errorf("ollama: %s", frame.Error), nil
		}
		if err := fn(frame); err != nil {
			return nil, err
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("ollama: read native chat frame (maximum %d bytes): %w", maxNativeStreamFrameBytes, err)
	}
	return nil, nil
}

func (a *api) embed(ctx context.Context, req nativeEmbedRequest) (*nativeEmbedResponse, error) {
	response, err := a.request(ctx, "/api/embed", req, "application/json")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(http.MaxBytesReader(nil, response.Body, maxNativeResponseBytes))
	if err != nil {
		return nil, &httpguard.TransportError{Err: fmt.Errorf("ollama: read embed response: %w", err)}
	}
	result := new(nativeEmbedResponse)
	if err := jsonv2.Unmarshal(body, result); err != nil {
		return nil, fmt.Errorf("%w: ollama: decode embed response: %w", embedding.ErrInvalidResponse, err)
	}
	return result, nil
}

func (a *api) request(
	ctx context.Context,
	path string,
	requestValue any,
	accept string,
) (*http.Response, error) {
	body, err := jsonv2.Marshal(requestValue)
	if err != nil {
		return nil, &httpguard.RequestError{Err: err}
	}
	endpoint := a.baseURL.JoinPath(path)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, &httpguard.RequestError{Err: err}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", accept)
	request.Header.Set("User-Agent", "scope-ollama")
	var attempts httpguard.Attempts
	response, err := attempts.Apply(request, a.httpClient.Do)
	if err != nil {
		return nil, attempts.Wrap(err)
	}
	if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
		return response, nil
	}
	defer response.Body.Close()
	errorBody, readErr := io.ReadAll(io.LimitReader(response.Body, maxNativeErrorBytes))
	return nil, attempts.ResponseError(errors.Join(providerError(errorBody), readErr))
}

func providerError(body []byte) error {
	var providerFailure struct {
		Error string `json:"error"`
	}
	if err := jsonv2.Unmarshal(body, &providerFailure); err != nil || providerFailure.Error == "" {
		providerFailure.Error = string(body)
	}
	if providerFailure.Error == "" {
		return nil
	}
	return fmt.Errorf("ollama: %s", providerFailure.Error)
}
