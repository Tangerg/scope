// Package restapi sends the requests of an adapter that calls a REST API
// without a provider SDK. Resty builds the URL and the headers; this package
// encodes the body, sends the request, and reads the response under a limit.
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

// New returns a resty client whose requests reach only the origin of
// config.BaseURL. Send them through [Open], [Read], or [Exchange].
func New(ctx context.Context, config httpguard.Config) (*resty.Client, error) {
	owned, err := httpguard.New(ctx, config)
	if err != nil {
		return nil, err
	}
	return resty.NewWithClient(owned).SetBaseURL(config.BaseURL), nil
}

// Open sends request and returns a successful response with its body unread and
// unlimited. The caller closes the body. A [Form] is sent as
// multipart/form-data, bytes and readers are sent as they are, and any other
// body is sent as JSON.
//
// It fails with an [httpguard.RequestError] if nothing was sent, with an
// [httpguard.TransportError] if the exchange is incomplete, and with an
// [httpguard.ResponseError] if the status is not 2xx.
func Open(request *resty.Request, method, path string) (*http.Response, error) {
	if err := request.Context().Err(); err != nil {
		return nil, &httpguard.RequestError{Err: err}
	}
	if err := encodeBody(request); err != nil {
		return nil, &httpguard.RequestError{Err: err}
	}
	ctx, sent := httpguard.WithSendTrace(request.Context())
	response, err := request.SetContext(ctx).SetDoNotParseResponse(true).Execute(method, path)
	switch {
	// resty returns no response for a request that it could not build.
	case err != nil && (response == nil || !sent()):
		return nil, &httpguard.RequestError{Err: err}
	case err != nil:
		return nil, httpguard.Attempts{response.RawResponse}.Wrap(err)
	case !response.IsSuccess():
		_ = response.RawBody().Close()
		return nil, httpguard.NewResponseError(response.StatusCode(), response.Header(), nil)
	}
	return response.RawResponse, nil
}

// resty copies every body except a reader.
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

// Read sends request as [Open] does and returns the whole body and the headers.
// A body larger than maxBytes fails with an [httpguard.TransportError] that
// wraps an [http.MaxBytesError].
func Read(request *resty.Request, method, path string, maxBytes int64) ([]byte, http.Header, error) {
	response, err := Open(request, method, path)
	if err != nil {
		return nil, nil, err
	}
	body, err := io.ReadAll(http.MaxBytesReader(nil, response.Body, maxBytes))
	if err = errors.Join(err, response.Body.Close()); err != nil {
		return nil, nil, &httpguard.TransportError{Err: err}
	}
	return body, response.Header, nil
}

// Decode decodes body as a T. An empty body, null, and a body that is no T fail
// with an error that wraps invalid.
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

// Exchange sends request with [Read], within
// [httpguard.DefaultMaxJSONResponseBytes], decodes the answer with [Decode],
// and also returns the body.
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
