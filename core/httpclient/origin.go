package httpclient

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const (
	schemeHTTP       = "http"
	schemeHTTPS      = "https"
	portHTTP         = "80"
	portHTTPS        = "443"
	maxHTTPRedirects = 10
)

// ErrOriginNotAllowed prevents an API credential or request body from reaching
// an origin other than the one configured by its owner.
var ErrOriginNotAllowed = errors.New("httpclient: request origin is not authorized")

// Origin is an immutable HTTP origin. Only hierarchical URLs are admitted, so
// Opaque cannot replace the checked authority on the wire. Equality includes
// the scheme, host, and effective port; its zero value authorizes no requests.
type Origin struct {
	scheme string
	host   string
	port   string
}

// ParseBaseURL admits a configured API base URL: an absolute HTTP(S) URL with
// a host and an optional base path. User information would carry a credential
// the binding does not own, and a query or fragment cannot prefix the resource
// paths appended to it. The raw text is checked because url.URL drops an
// empty fragment.
func ParseBaseURL(raw string) (*url.URL, error) {
	endpoint, _, err := parseBaseURL(raw)
	return endpoint, err
}

func parseBaseURL(raw string) (*url.URL, Origin, error) {
	endpoint, err := url.Parse(raw)
	if err != nil {
		return nil, Origin{}, fmt.Errorf("base URL must be an absolute HTTP(S) URL: %w", err)
	}
	origin, err := NewOrigin(endpoint)
	if err != nil {
		return nil, Origin{}, err
	}
	if strings.ContainsAny(raw, "?#") {
		return nil, Origin{}, errors.New("base URL must not contain a query or fragment")
	}
	return endpoint, origin, nil
}

// ParseOrigin admits a configured origin: a base URL with no path beyond "/",
// so a value that names a resource cannot be mistaken for the authority it
// grants.
func ParseOrigin(raw string) (Origin, error) {
	endpoint, origin, err := parseBaseURL(raw)
	if err != nil {
		return Origin{}, err
	}
	if endpoint.Path != "" && endpoint.Path != "/" {
		return Origin{}, errors.New("origin must contain only a scheme, host, and port")
	}
	return origin, nil
}

// NewOrigin takes the origin of an absolute, hierarchical HTTP(S) URL. Its
// path, query, and fragment name a resource and do not affect the origin.
func NewOrigin(endpoint *url.URL) (Origin, error) {
	if endpoint == nil || endpoint.Opaque != "" || endpoint.User != nil || endpoint.Hostname() == "" {
		return Origin{}, errors.New("endpoint must be hierarchical, have a host, and have no user information")
	}
	port := endpoint.Port()
	switch endpoint.Scheme {
	case schemeHTTP:
		if port == "" {
			port = portHTTP
		}
	case schemeHTTPS:
		if port == "" {
			port = portHTTPS
		}
	default:
		return Origin{}, errors.New("endpoint scheme must be HTTP or HTTPS")
	}
	return Origin{scheme: endpoint.Scheme, host: strings.ToLower(endpoint.Hostname()), port: port}, nil
}

// ValidateRequest checks both the destination URL and the authority sent on the
// wire, because Request.Host can override URL.Host without changing the URL.
func (o Origin) ValidateRequest(request *http.Request) error {
	return Origins{o}.ValidateRequest(request)
}

func (o Origin) unauthorized() error {
	return fmt.Errorf("%w: %s://%s", ErrOriginNotAllowed, o.scheme, net.JoinHostPort(o.host, o.port))
}

// Destination authorizes the target of one request, including the authority
// written to the wire. Origins is the fixed-set Destination; a provider whose
// output hosts follow a rule supplies its own.
type Destination interface {
	ValidateRequest(request *http.Request) error
}

// Origins is a set of authorized origins. A request is authorized when its
// destination, including the authority written to the wire, is one of them.
type Origins []Origin

func (o Origins) ValidateRequest(request *http.Request) error {
	if request == nil {
		return fmt.Errorf("%w: request is nil", ErrOriginNotAllowed)
	}
	destination, err := NewOrigin(request.URL)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrOriginNotAllowed, err)
	}
	if !slices.Contains(o, destination) {
		return destination.unauthorized()
	}
	if request.Host != "" && request.Host != request.URL.Host {
		authority, err := NewOrigin(&url.URL{Scheme: request.URL.Scheme, Host: request.Host})
		if err != nil {
			return fmt.Errorf("%w: %w", ErrOriginNotAllowed, err)
		}
		if authority != destination {
			return authority.unauthorized()
		}
	}
	return nil
}
