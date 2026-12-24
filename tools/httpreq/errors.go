package httpreq

import (
	"errors"
	"fmt"
)

var (
	ErrNilClient               = errors.New("httpreq: client must not be nil")
	ErrNilRequest              = errors.New("httpreq: request must not be nil")
	ErrMissingAllowedHosts     = errors.New("httpreq: allowed hosts must not be empty; configure an explicit network allowlist")
	ErrInvalidClientConfig     = errors.New("httpreq: client configuration is invalid")
	ErrInvalidHostPattern      = errors.New("httpreq: host pattern is invalid")
	ErrEmptyURL                = errors.New("httpreq: url must not be empty")
	ErrInvalidURL              = errors.New("httpreq: url must be an absolute http(s) URL")
	ErrInvalidMethod           = errors.New("httpreq: method must be GET, HEAD, POST, PUT, PATCH, or DELETE")
	ErrInvalidRequestTimeout   = fmt.Errorf("httpreq: timeout_ms must be between 1 and %d when set", MaxRequestTimeout.Milliseconds())
	ErrHostNotAllowed          = errors.New("httpreq: host is not allowed by client policy")
	ErrAddressNotAllowed       = errors.New("httpreq: connection address is not allowed by client policy")
	ErrNoConnection            = errors.New("httpreq: no connection to host")
	ErrHostHeaderOverride      = errors.New("httpreq: model-supplied Host header overrides are prohibited")
	ErrBodyNotAllowed          = errors.New("httpreq: method does not carry a request body")
	ErrDuplicateQueryParameter = errors.New("httpreq: query parameter is named by both the URL and Query")
	ErrDuplicateHeader         = errors.New("httpreq: header names one field more than once")
	ErrInvalidHeaderField      = errors.New("httpreq: header name or value is not valid HTTP syntax")
	ErrMethodNotAllowed        = errors.New("httpreq: method is not allowed by client policy")
	ErrRedirectBody            = errors.New("httpreq: a redirect cannot replay a request body to another origin")
	ErrRedirectLimitReached    = errors.New("httpreq: redirect limit reached")

	// ErrNotSent reports that [Client.Do] refused a request, or found no
	// connection for it, before it sent anything. The other errors can also come
	// from a redirect, when the first request has been sent.
	ErrNotSent = errors.New("httpreq: request was not sent")
)
