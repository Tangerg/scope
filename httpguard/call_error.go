package httpguard

import (
	"cmp"
	"fmt"
	"net/http"
)

const maximumRequestIDBytes = 128

// RequestError reports that a call failed before it sent a request.
type RequestError struct{ Err error }

func (r *RequestError) Error() string { return r.Err.Error() }

func (r *RequestError) Unwrap() error { return r.Err }

func (*RequestError) Sent() bool { return false }

func (*RequestError) Answered() bool { return false }

// TransportError reports that a call sent a request and got no complete, valid
// answer, so its remote outcome is unknown.
type TransportError struct{ Err error }

func (t *TransportError) Error() string { return t.Err.Error() }

func (t *TransportError) Unwrap() error { return t.Err }

func (*TransportError) Sent() bool { return true }

func (*TransportError) Answered() bool { return false }

// ResponseError reports a response that states a failure, by its status or in
// the body of a successful status. It has the status, the request ID, and the
// headers, such as Retry-After, but not the body.
type ResponseError struct {
	statusCode int
	requestID  string
	header     http.Header
	cause      error
}

const (
	headerRequestID  = "Request-Id"
	headerXRequestID = "X-Request-Id"
)

// NewResponseError returns the error of a response. A cause explains the
// failure, its text becomes part of the error, and it can be nil.
func NewResponseError(statusCode int, header http.Header, cause error) *ResponseError {
	requestID := cmp.Or(header.Get(headerRequestID), header.Get(headerXRequestID))
	if !validRequestID(requestID) {
		requestID = ""
	}
	return &ResponseError{statusCode: statusCode, requestID: requestID, header: header.Clone(), cause: cause}
}

func (r *ResponseError) Error() string {
	message := fmt.Sprintf("http response: status %d", r.statusCode)
	if r.requestID != "" {
		message += " (request_id=" + r.requestID + ")"
	}
	if r.cause != nil {
		message += ": " + r.cause.Error()
	}
	return message
}

func (r *ResponseError) Unwrap() error { return r.cause }

func (*ResponseError) Sent() bool { return true }

func (*ResponseError) Answered() bool { return true }

func (r *ResponseError) HTTPStatus() int { return r.statusCode }

func (r *ResponseError) HTTPHeader() http.Header { return r.header.Clone() }

func (r *ResponseError) RequestID() string { return r.requestID }

func validRequestID(value string) bool {
	if len(value) > maximumRequestIDBytes {
		return false
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' || character >= '0' && character <= '9' {
			continue
		}
		switch character {
		case '-', '_', '.', ':', '/':
		default:
			return false
		}
	}
	return true
}
