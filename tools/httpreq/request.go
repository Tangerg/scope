package httpreq

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Tangerg/scope/tools/internal/toolinput"

	"golang.org/x/net/http/httpguts"

	"github.com/Tangerg/scope/jsonschema"
)

const authorityHeader = "Host"

type Request struct {
	URL       string            `json:"url" jsonschema:"minLength=1" jsonschema_description:"Absolute http(s) URL. Host must match the configured allowlist."`
	Method    Method            `json:"method,omitempty" jsonschema_description:"HTTP method: GET (default), HEAD, POST, PUT, PATCH, or DELETE. Must be in the configured method allowlist."`
	Headers   map[string]string `json:"headers,omitempty" jsonschema_description:"Optional request headers. Values here override this tool's configured default headers. Host overrides are prohibited; authority comes from the URL."`
	Query     map[string]string `json:"query,omitempty" jsonschema_description:"Optional query parameters appended to the URL; a name must not also appear in the URL's own query."`
	Body      string            `json:"body,omitempty" jsonschema_description:"Optional request body for POST, PUT, PATCH, or DELETE; GET and HEAD carry none. For JSON, pass a JSON-encoded string and set Content-Type via Headers."`
	TimeoutMS int               `json:"timeout_ms,omitzero" jsonschema_description:"Per-call timeout in milliseconds, within the supported request limit. Omit to use the configured default."`
}

func (r *Request) timeout(fallback time.Duration) time.Duration {
	if r.TimeoutMS > 0 {
		return time.Duration(r.TimeoutMS) * time.Millisecond
	}
	return fallback
}

func (r *Request) Validate() error {
	_, _, err := r.admit()
	return toolinput.Rejection(err)
}

// admit checks every rule the request alone decides, and returns the canonical
// method and the complete target it asks for.
func (r *Request) admit() (Method, *url.URL, error) {
	if r == nil {
		return "", nil, ErrNilRequest
	}
	rawURL := strings.TrimSpace(r.URL)
	if rawURL == "" {
		return "", nil, ErrEmptyURL
	}
	target, err := url.Parse(rawURL)
	if err != nil || target.Hostname() == "" || target.User != nil {
		return "", nil, ErrInvalidURL
	}
	if _, supported := schemeDefaultPort(target.Scheme); !supported {
		return "", nil, ErrInvalidURL
	}
	method, err := r.Method.Normalize()
	if err != nil {
		return "", nil, err
	}
	if r.Body != "" && !method.carriesBody() {
		return "", nil, fmt.Errorf("%w: %s", ErrBodyNotAllowed, method)
	}
	for name := range r.Headers {
		if http.CanonicalHeaderKey(name) == authorityHeader {
			return "", nil, ErrHostHeaderOverride
		}
	}
	if headerErr := validateHeaderFields(r.Headers); headerErr != nil {
		return "", nil, headerErr
	}
	// The URL and Query both name query parameters; one name given by both
	// would be sent twice and leave the server to pick a value.
	query, err := url.ParseQuery(target.RawQuery)
	if err != nil {
		return "", nil, fmt.Errorf("%w: query parameters cannot be checked for duplicate ownership: %w", ErrInvalidURL, err)
	}
	for name, value := range r.Query {
		if query.Has(name) {
			return "", nil, fmt.Errorf("%w: %q", ErrDuplicateQueryParameter, name)
		}
		query.Set(name, value)
	}
	if len(r.Query) != 0 {
		target.RawQuery = query.Encode()
	}
	if r.TimeoutMS < 0 || r.TimeoutMS > int(MaxRequestTimeout/time.Millisecond) {
		return "", nil, ErrInvalidRequestTimeout
	}
	return method, target, nil
}

// validateHeaderFields admits one syntactically valid entry per HTTP field.
// Illegal names or values (empty names, spaces, CR/LF) are rejected here so a
// request fails admission with a definite failure instead of being handed to the
// transport, which rejects them before dialing and surfaces an unclassified
// error. A field name is case-insensitive, so two keys naming one field would
// leave map iteration order to choose the value sent. The invalid value is never
// echoed, only the field it belongs to.
func validateHeaderFields(headers map[string]string) error {
	names := make(map[string]string, len(headers))
	for name, value := range headers {
		if !httpguts.ValidHeaderFieldName(name) {
			return fmt.Errorf("%w: name %q", ErrInvalidHeaderField, name)
		}
		if !httpguts.ValidHeaderFieldValue(value) {
			return fmt.Errorf("%w: value for %q", ErrInvalidHeaderField, name)
		}
		field := http.CanonicalHeaderKey(name)
		if previous, duplicate := names[field]; duplicate {
			return fmt.Errorf("%w: %q and %q", ErrDuplicateHeader, previous, name)
		}
		names[field] = name
	}
	return nil
}

func (Request) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{
		"timeout_ms": {Minimum: new(float64(1)), Maximum: new(float64(MaxRequestTimeout / time.Millisecond))},
	}}
}
