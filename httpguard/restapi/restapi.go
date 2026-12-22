// Package restapi is the one construction and JSON exchange for adapters that
// address a REST API through resty rather than a provider SDK. The client is
// bound to its configured origin, decodes with encoding/json/v2, and admits a
// bounded response body.
package restapi

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/httpguard"
)

const mediaTypeJSON = "application/json"

var errEmptyBody = errors.New("restapi: response body is empty")

// Config describes the REST API a client from New addresses.
type Config struct {
	// HTTPClient is copied before the origin restriction is applied; the
	// caller keeps ownership of its transport.
	HTTPClient *http.Client
	BaseURL    string
	// MaxResponseBytes bounds every response body; zero selects
	// httpguard.DefaultMaxJSONResponseBytes.
	MaxResponseBytes int
	// RejectRedirects binds resource-scoped requests to the original URL.
	RejectRedirects bool
}

// New returns a resty client whose requests reach only the configured origin.
// Authentication and media-type headers stay with the adapter, which owns its
// provider's protocol.
func New(ctx context.Context, config Config) (*resty.Client, error) {
	if config.MaxResponseBytes < 0 {
		return nil, errors.New("restapi: MaxResponseBytes must not be negative")
	}
	owned, err := httpguard.New(ctx, httpguard.Config{
		HTTPClient:      config.HTTPClient,
		BaseURL:         config.BaseURL,
		RejectRedirects: config.RejectRedirects,
	})
	if err != nil {
		return nil, err
	}
	limit := cmp.Or(config.MaxResponseBytes, httpguard.DefaultMaxJSONResponseBytes)
	client := resty.NewWithClient(owned).SetBaseURL(config.BaseURL).SetResponseBodyLimit(limit)
	client.SetJSONMarshaler(func(value any) ([]byte, error) { return jsonv2.Marshal(value) }).
		SetJSONUnmarshaler(func(data []byte, value any) error { return jsonv2.Unmarshal(data, value) })
	return client, nil
}

// Exchange returns one complete JSON response and the original body. The
// caller may discard the body or retain it as provider evidence. Both results
// are nil on error. Exchange rejects requests with SetResult before sending
// them. Resty could otherwise mutate another target before decoding fails.
//
// Each failure keeps its own class. [TransportError] marks an incomplete
// request or read, [httpguard.ResponseError] a non-2xx status without its
// body, and invalid a complete success whose body is absent or is not a T.
// The caller passes the sentinel its contract publishes for that outcome,
// because only Exchange sees every body it refuses to decode.
func Exchange[T any](request *resty.Request, method, path string, invalid error) (*T, json.RawMessage, error) {
	if request.Result != nil {
		return nil, nil, errors.New("restapi: Exchange requires a request without SetResult")
	}
	if request.Header.Get("Accept") == "" {
		request.SetHeader("Accept", mediaTypeJSON)
	}
	response, err := request.Execute(method, path)
	if err != nil {
		return nil, nil, &TransportError{Err: err}
	}
	if !response.IsSuccess() {
		return nil, nil, httpguard.NewResponseError(response.StatusCode(), response.Header())
	}
	body := response.Body()
	value := bytes.Trim(body, " \t\n\r")
	if len(value) == 0 || bytes.Equal(value, []byte("null")) {
		return nil, nil, fmt.Errorf("%w: HTTP %d: %w", invalid, response.StatusCode(), errEmptyBody)
	}
	result := new(T)
	if err := jsonv2.Unmarshal(body, result); err != nil {
		return nil, nil, fmt.Errorf("%w: decode HTTP %d response: %w", invalid, response.StatusCode(), err)
	}
	return result, body, nil
}

// TransportError reports that the request was not sent or its response was
// not completely read, so the remote outcome is unknown. The transport's error
// stays in the chain; a consumer whose contract must not adopt transport
// failures as its own outcomes detaches it at that boundary.
type TransportError struct{ Err error }

func (t *TransportError) Error() string { return t.Err.Error() }

func (t *TransportError) Unwrap() error { return t.Err }
