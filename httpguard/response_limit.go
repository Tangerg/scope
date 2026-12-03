package httpguard

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// ResponseBodyLimit admits bytes as they are read, before a decoder can allocate
// for an untrusted response. The HTTP client still owns retries and body closure.
type ResponseBodyLimit int64

func (r ResponseBodyLimit) Apply(request *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	return r.limit(request, next, false)
}

// Successful streaming bodies have a per-event contract, so their error
// envelopes must be bounded without imposing a limit on the entire stream.
func (r ResponseBodyLimit) ApplyErrors(request *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	return r.limit(request, next, true)
}

// ApplyEventStream serves SDK streaming calls, whose decoders read every
// successful body as server-sent events. Each event of a successful response
// and the whole body of every other response is bounded, so long-lived streams
// keep backpressure without a total byte ceiling.
func (r ResponseBodyLimit) ApplyEventStream(request *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	if r <= 0 {
		return nil, errors.New("httpguard: response body limit must be positive")
	}
	if next == nil {
		return nil, errors.New("httpguard: next request handler must not be nil")
	}
	response, err := next(request)
	if err != nil {
		return response, err
	}
	FrameLimit{MaxBytes: int64(r), TooLarge: &http.MaxBytesError{Limit: int64(r)}}.Limit(response, BodyEvents)
	return response, nil
}

func (r ResponseBodyLimit) limit(request *http.Request, next func(*http.Request) (*http.Response, error), errorsOnly bool) (*http.Response, error) {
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
	if errorsOnly && response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
		return response, nil
	}
	response.Body = http.MaxBytesReader(nil, response.Body, int64(r))
	return response, nil
}

// ResponseBudget is one aggregate byte grant shared by every response of an
// operation, such as the pages of a listing, so a scan that follows a server's
// pagination cannot read more in total than its caller granted. Each body is
// charged for the bytes read even if it fails. A successful body must be one
// JSON value. An exhausted grant stops before another request is sent.
// It is not safe for concurrent use.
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
	if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices && !jsontext.Value(content).IsValid() {
		return nil, errors.New("httpguard: budgeted response is not valid JSON")
	}
	response.Body = io.NopCloser(bytes.NewReader(content))
	return response, nil
}
