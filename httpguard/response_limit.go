package httpguard

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
)

const DefaultMaxJSONResponseBytes = 32 << 20

// ResponseBodyLimit is the number of bytes a response body may have, and must
// be positive. A read past it fails with an [http.MaxBytesError]. Its methods
// are SDK middleware: they send request through next and limit the body of its
// response.
type ResponseBodyLimit int64

func (r ResponseBodyLimit) Apply(request *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	return r.apply(request, next, r.document)
}

// ApplyErrors limits only the bodies of failed responses.
func (r ResponseBodyLimit) ApplyErrors(request *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	return r.apply(request, next, nil)
}

// ApplyEventStream limits each server-sent event of a successful response, and
// the whole body of any other response.
func (r ResponseBodyLimit) ApplyEventStream(request *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	return r.apply(request, next, r.events)
}

func (r ResponseBodyLimit) document(body io.ReadCloser) io.ReadCloser {
	return http.MaxBytesReader(nil, body, int64(r))
}

func (r ResponseBodyLimit) events(body io.ReadCloser) io.ReadCloser {
	limit := FrameLimit{MaxBytes: int64(r), TooLarge: &http.MaxBytesError{Limit: int64(r)}}
	return limit.bound(body, lineStart)
}

func (r ResponseBodyLimit) apply(request *http.Request, next func(*http.Request) (*http.Response, error), onSuccess func(io.ReadCloser) io.ReadCloser) (*http.Response, error) {
	if r <= 0 {
		return nil, errors.New("httpguard: response body limit must be positive")
	}
	if next == nil {
		return nil, errors.New("httpguard: next request handler must not be nil")
	}
	response, err := next(request)
	if err != nil || response == nil || response.Body == nil {
		return response, err
	}
	if !successful(response) {
		response.Body = r.document(response.Body)
	} else if onSuccess != nil {
		response.Body = onSuccess(response.Body)
	}
	return response, nil
}

// ResponseBudget is a number of bytes that the responses of one operation
// share, such as the pages of a listing. It reads every body in full and counts
// its bytes even if the read fails. A successful body must be one JSON value.
// Once nothing is left, it fails without sending the request. It is not safe
// for concurrent use.
type ResponseBudget struct {
	remaining int64
}

func NewResponseBudget(maxBytes int64) (*ResponseBudget, error) {
	if maxBytes <= 0 {
		return nil, errors.New("httpguard: response budget must be positive")
	}
	return &ResponseBudget{remaining: maxBytes}, nil
}

func (r *ResponseBudget) Apply(request *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	if next == nil {
		return nil, errors.New("httpguard: next request handler must not be nil")
	}
	if r.remaining == 0 {
		return nil, fmt.Errorf("httpguard: response budget exhausted: %w", &http.MaxBytesError{Limit: 0})
	}
	response, err := next(request)
	if err != nil || response == nil || response.Body == nil {
		return response, err
	}
	body := http.MaxBytesReader(nil, response.Body, r.remaining)
	content, readErr := io.ReadAll(body)
	r.remaining -= int64(len(content))
	if err := errors.Join(readErr, body.Close()); err != nil {
		return nil, fmt.Errorf("httpguard: read budgeted response: %w", err)
	}
	if successful(response) && !jsontext.Value(content).IsValid() {
		return nil, errors.New("httpguard: budgeted response is not valid JSON")
	}
	response.Body = io.NopCloser(bytes.NewReader(content))
	return response, nil
}
