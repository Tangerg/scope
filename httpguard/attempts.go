package httpguard

import (
	"fmt"
	"net/http"
	"slices"
)

// Attempts is the response to each request that one call sent, in order, or nil
// where none arrived. The zero value is ready for one call.
type Attempts []*http.Response

// Apply is SDK middleware, and must be the one next to the HTTP client. It
// sends request through next and records the response, unless [WithSendTrace]
// shows that the request was not sent. It does not send a request whose context
// has ended.
func (a *Attempts) Apply(request *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	if err := request.Context().Err(); err != nil {
		return nil, refuse(request, err)
	}
	ctx, sent := WithSendTrace(request.Context())
	response, err := next(request.WithContext(ctx))
	if response != nil || sent() {
		*a = append(*a, response)
	}
	return response, err
}

// Wrap returns the error that a call failed with as a [RequestError] if nothing
// was sent, as that of [Attempts.ResponseError] if the last response has a
// failure status, and otherwise as a [TransportError]. It returns nil for nil.
func (a Attempts) Wrap(err error) error {
	switch {
	case err == nil:
		return nil
	case len(a) == 0:
		return &RequestError{Err: err}
	case !refused(a[len(a)-1]):
		return &TransportError{Err: err}
	}
	return a.ResponseError(err)
}

// ResponseError returns cause as the failure that the last response states. The
// error is a [ResponseError], in a [TransportError] if an earlier attempt got no
// answer and can have succeeded.
func (a Attempts) ResponseError(cause error) error {
	last := a[len(a)-1]
	stated := NewResponseError(last.StatusCode, last.Header, cause)
	if slices.ContainsFunc(a[:len(a)-1], func(response *http.Response) bool { return !refused(response) }) {
		return &TransportError{Err: fmt.Errorf("an earlier attempt got no answer: %w", stated)}
	}
	return stated
}

func refused(response *http.Response) bool { return response != nil && !successful(response) }
