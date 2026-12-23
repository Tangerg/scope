package httpguard

import (
	"cmp"
	"fmt"
	"net/http"
)

const DefaultMaxJSONResponseBytes = 32 << 20

const maximumRequestIDBytes = 128

// ResponseError reports a response whose status is a failure. It has the
// status, the request ID, and the headers, such as Retry-After, but not the
// body.
type ResponseError struct {
	statusCode int
	requestID  string
	header     http.Header
}

const (
	headerRequestID  = "Request-Id"
	headerXRequestID = "X-Request-Id"
)

func NewResponseError(statusCode int, header http.Header) *ResponseError {
	requestID := cmp.Or(header.Get(headerRequestID), header.Get(headerXRequestID))
	if !validRequestID(requestID) {
		requestID = ""
	}
	return &ResponseError{statusCode: statusCode, requestID: requestID, header: header.Clone()}
}

func (r *ResponseError) Error() string {
	message := fmt.Sprintf("http response: status %d", r.statusCode)
	if r.requestID != "" {
		message += " (request_id=" + r.requestID + ")"
	}
	return message
}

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
