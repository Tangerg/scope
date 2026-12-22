// Package restapi is the one construction and exchange for adapters that
// address a REST API through resty rather than a provider SDK. Resty builds the
// URL and headers of a request; this package encodes the body, sends the
// request, and reads the response, so no answer is buffered past its limit and
// none is decoded by a second rule.
package restapi

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/httpguard"
)

const (
	headerAccept      = "Accept"
	headerContentType = "Content-Type"
	mediaTypeJSON     = "application/json"
)

var errEmptyBody = errors.New("restapi: response body is empty")

// New returns a resty client whose requests reach only the configured origin.
// Authentication and media-type headers stay with the adapter, which owns its
// provider's protocol. Send its requests through [Open], [Read], or [Exchange].
func New(ctx context.Context, config httpguard.Config) (*resty.Client, error) {
	owned, err := httpguard.New(ctx, config)
	if err != nil {
		return nil, err
	}
	return resty.NewWithClient(owned).SetBaseURL(config.BaseURL), nil
}

// Open sends request and returns its successful response with the body unread
// and unbounded, for a caller that consumes it as a stream and closes it. A
// [Form] is sent as multipart/form-data, and any other body that is neither bytes
// nor a reader as JSON.
//
// A [TransportError] marks an incomplete request, and an
// [httpguard.ResponseError] a non-2xx status without its body.
func Open(request *resty.Request, method, path string) (*http.Response, error) {
	if err := encodeBody(request); err != nil {
		return nil, err
	}
	response, err := request.SetDoNotParseResponse(true).Execute(method, path)
	if err != nil {
		return nil, &TransportError{Err: err}
	}
	if !response.IsSuccess() {
		_ = response.RawBody().Close()
		return nil, httpguard.NewResponseError(response.StatusCode(), response.Header())
	}
	return response.RawResponse, nil
}

// encodeBody hands resty a reader, the one body it sends without copying.
func encodeBody(request *resty.Request) error {
	switch body := request.Body.(type) {
	case nil, io.Reader:
	case []byte:
		request.SetBody(bytes.NewReader(body))
	case Form:
		encoded, contentType, err := body.encode()
		if err != nil {
			return fmt.Errorf("restapi: encode request body: %w", err)
		}
		request.SetBody(bytes.NewReader(encoded)).SetHeader(headerContentType, contentType)
	default:
		encoded, err := jsonv2.Marshal(body)
		if err != nil {
			return fmt.Errorf("restapi: encode request body: %w", err)
		}
		request.SetBody(bytes.NewReader(encoded)).SetHeader(headerContentType, mediaTypeJSON)
	}
	return nil
}

// Read sends request and returns the complete body and headers of its success.
// It fails as [Open] does, and with a [TransportError] holding an
// [http.MaxBytesError] when the body is larger than maxBytes.
func Read(request *resty.Request, method, path string, maxBytes int64) ([]byte, http.Header, error) {
	response, err := Open(request, method, path)
	if err != nil {
		return nil, nil, err
	}
	body, err := io.ReadAll(http.MaxBytesReader(nil, response.Body, maxBytes))
	if err = errors.Join(err, response.Body.Close()); err != nil {
		return nil, nil, &TransportError{Err: err}
	}
	return body, response.Header, nil
}

// Decode returns the T a complete body holds. A body that is absent, null, or
// not a T fails with invalid, the sentinel the caller's contract publishes for
// an answer it cannot use.
func Decode[T any](body []byte, invalid error) (*T, error) {
	value := bytes.Trim(body, " \t\n\r")
	if len(value) == 0 || bytes.Equal(value, []byte("null")) {
		return nil, fmt.Errorf("%w: %w", invalid, errEmptyBody)
	}
	result := new(T)
	if err := jsonv2.Unmarshal(body, result); err != nil {
		return nil, fmt.Errorf("%w: decode response: %w", invalid, err)
	}
	return result, nil
}

// Exchange is [Read] followed by [Decode] for a JSON answer within
// [httpguard.DefaultMaxJSONResponseBytes]. It also returns the original body,
// which the caller may retain as provider evidence.
func Exchange[T any](request *resty.Request, method, path string, invalid error) (*T, json.RawMessage, error) {
	if request.Header.Get(headerAccept) == "" {
		request.SetHeader(headerAccept, mediaTypeJSON)
	}
	body, _, err := Read(request, method, path, httpguard.DefaultMaxJSONResponseBytes)
	if err != nil {
		return nil, nil, err
	}
	result, err := Decode[T](body, invalid)
	if err != nil {
		return nil, nil, err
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
