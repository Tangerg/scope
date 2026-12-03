// Package restapi is the one construction and JSON exchange for adapters that
// address a REST API through resty rather than a provider SDK. The client is
// bound to its configured origin, decodes with encoding/json/v2, and admits a
// bounded response body.
package restapi

import (
	"bytes"
	"cmp"
	"context"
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
	MaxResponseBytes int64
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
	limit := cmp.Or(config.MaxResponseBytes, int64(httpguard.DefaultMaxJSONResponseBytes))
	client := resty.NewWithClient(owned).SetBaseURL(config.BaseURL).SetResponseBodyLimit(int(limit))
	client.SetJSONMarshaler(func(value any) ([]byte, error) { return jsonv2.Marshal(value) }).
		SetJSONUnmarshaler(func(data []byte, value any) error { return jsonv2.Unmarshal(data, value) })
	return client, nil
}

// Exchange sends request and decodes one JSON document into result. It
// decodes the admitted body itself, whatever the Content-Type, because resty
// silently skips decoding for a 204 response or a non-JSON media type; an
// empty or null body is a failure rather than an empty result. A non-2xx
// status is an httpguard.ResponseError that keeps the status and headers but
// never the remote body, and a request or body that did not complete is a
// [TransportError]. A decode error stays in the returned chain so the adapter
// can classify the document it rejected.
func Exchange(request *resty.Request, method, path string, result any) error {
	if request.Header.Get("Accept") == "" {
		request.SetHeader("Accept", mediaTypeJSON)
	}
	response, err := request.Execute(method, path)
	if err != nil {
		return &TransportError{Err: err}
	}
	if !response.IsSuccess() {
		return httpguard.NewResponseError(response.StatusCode(), response.Header())
	}
	body := bytes.TrimSpace(response.Body())
	if len(body) == 0 || bytes.Equal(body, []byte("null")) {
		return fmt.Errorf("HTTP %d: %w", response.StatusCode(), errEmptyBody)
	}
	if err := jsonv2.Unmarshal(body, result); err != nil {
		return fmt.Errorf("restapi: decode HTTP %d response: %w", response.StatusCode(), err)
	}
	return nil
}

// TransportError reports that the request was not sent or its response was
// not completely read, so the remote outcome is unknown. The transport's error
// stays in the chain; a consumer whose contract must not adopt transport
// failures as its own outcomes detaches it at that boundary.
type TransportError struct{ Err error }

func (e *TransportError) Error() string { return e.Err.Error() }

func (e *TransportError) Unwrap() error { return e.Err }
