package httpguard

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

const (
	schemeHTTP       = "http"
	schemeHTTPS      = "https"
	portHTTP         = "80"
	portHTTPS        = "443"
	localhostName    = "localhost"
	maxHTTPRedirects = 10
)

// ErrOriginNotAllowed reports a request or a redirect to an origin that its
// client does not allow.
var ErrOriginNotAllowed = errors.New("httpguard: request origin is not authorized")

// Origin is the scheme, canonical host, and effective port of an HTTP or HTTPS
// URL. Origins compare with ==. The zero value allows no request.
type Origin struct {
	scheme string
	host   string
	port   string
}

// String returns the origin as scheme://host:port.
func (o Origin) String() string {
	return o.scheme + "://" + net.JoinHostPort(o.host, o.port)
}

// NewOrigin returns the origin of endpoint, which must satisfy [NewEndpoint],
// and ignores the path, query, and fragment.
func NewOrigin(endpoint *url.URL) (Origin, error) {
	admitted, err := NewEndpoint(endpoint)
	if err != nil {
		return Origin{}, err
	}
	return admitted.Origin(), nil
}

// ParseOrigin parses an origin and refuses a path other than "/", a query, and
// a fragment.
func ParseOrigin(raw string) (Origin, error) {
	endpoint, err := ParseEndpoint(raw)
	if err != nil {
		return Origin{}, err
	}
	if !endpoint.IsOrigin() {
		return Origin{}, errors.New("origin must contain only a scheme, host, and port")
	}
	return endpoint.Origin(), nil
}

// ParseOrigins parses each value with [ParseOrigin].
func ParseOrigins(raw []string) (Origins, error) {
	origins := make(Origins, len(raw))
	for index, value := range raw {
		origin, err := ParseOrigin(value)
		if err != nil {
			return nil, fmt.Errorf("origin %d: %w", index, err)
		}
		origins[index] = origin
	}
	return origins, nil
}

// ParseBaseURL parses the [Endpoint] that resource paths are appended to. It
// may have a path, but no query or fragment.
func ParseBaseURL(raw string) (Endpoint, error) {
	endpoint, err := ParseEndpoint(raw)
	if err != nil {
		return Endpoint{}, fmt.Errorf("base URL must be an absolute HTTP(S) URL: %w", err)
	}
	if endpoint.HasQuery() || endpoint.HasFragment() {
		return Endpoint{}, errors.New("base URL must not contain a query or fragment")
	}
	return endpoint, nil
}

// Endpoint is an absolute HTTP or HTTPS URL with a canonical host and without
// user information.
type Endpoint struct {
	url url.URL
	// url.URL drops an empty fragment, which still ends the resource path.
	fragment bool
}

// ParseEndpoint parses raw. Its errors leave raw out, because it can contain a
// credential.
func ParseEndpoint(raw string) (Endpoint, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		// url.Error retains the complete URL, which may contain credentials.
		if failure, ok := errors.AsType[*url.Error](err); ok {
			err = failure.Err
		}
		return Endpoint{}, fmt.Errorf("parse URL: %w", err)
	}
	endpoint, err := NewEndpoint(parsed)
	if err != nil {
		return Endpoint{}, err
	}
	endpoint.fragment = strings.ContainsRune(raw, '#')
	return endpoint, nil
}

// NewEndpoint returns a copy of u with a canonical host. It refuses an opaque URL.
func NewEndpoint(u *url.URL) (Endpoint, error) {
	if u == nil {
		return Endpoint{}, errors.New("URL is nil")
	}
	if u.User != nil {
		return Endpoint{}, errors.New("URL credentials are not allowed")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != schemeHTTP && scheme != schemeHTTPS {
		return Endpoint{}, errors.New("endpoint scheme must be HTTP or HTTPS")
	}
	if u.Opaque != "" || u.Hostname() == "" {
		return Endpoint{}, errors.New("an absolute URL with a host is required")
	}
	if port := u.Port(); port != "" {
		if value, err := strconv.ParseUint(port, 10, 16); err != nil || value == 0 {
			return Endpoint{}, errors.New("port must be between 1 and 65535")
		}
	}
	host, err := canonicalHost(u.Hostname())
	if err != nil {
		return Endpoint{}, err
	}
	if host == "" {
		return Endpoint{}, errors.New("an absolute URL with a host is required")
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" {
		host += ":" + port
	}
	normalized := *u
	normalized.Scheme = scheme
	normalized.Host = host
	return Endpoint{url: normalized, fragment: u.Fragment != ""}, nil
}

func canonicalHost(host string) (string, error) {
	if address, err := netip.ParseAddr(host); err == nil {
		return address.String(), nil
	}
	// IDNA rejects names with underscores that net/http accepts.
	if strings.ContainsFunc(host, func(char rune) bool { return char > unicode.MaxASCII }) {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return "", fmt.Errorf("hostname: %w", err)
		}
		host = ascii
	}
	return strings.ToLower(host), nil
}

// URL returns a copy.
func (e Endpoint) URL() *url.URL {
	clone := e.url
	return &clone
}

// CanonicalBase returns the endpoint with its effective port and a cleaned
// path, without a trailing slash, query, or fragment. An escaped slash in the
// path stays escaped.
func (e Endpoint) CanonicalBase() string {
	origin := e.Origin()
	path := e.url.JoinPath()
	base := url.URL{Scheme: origin.scheme, Host: net.JoinHostPort(origin.host, origin.port), Path: path.Path, RawPath: path.RawPath}
	return strings.TrimRight(base.String(), "/")
}

func (e Endpoint) String() string { return e.url.String() }

// Secure reports whether the scheme is HTTPS.
func (e Endpoint) Secure() bool { return e.url.Scheme == schemeHTTPS }

// Loopback reports whether the host is localhost or a loopback IP address.
func (e Endpoint) Loopback() bool {
	return e.url.Hostname() == localhostName || e.LoopbackIP()
}

// LoopbackIP reports whether the host is a loopback IP address without a zone.
func (e Endpoint) LoopbackIP() bool {
	address, err := netip.ParseAddr(e.url.Hostname())
	return err == nil && address.Zone() == "" && address.IsLoopback()
}

// HasQuery reports whether the URL has a query, including an empty one.
func (e Endpoint) HasQuery() bool { return e.url.RawQuery != "" || e.url.ForceQuery }

// HasFragment reports whether the URL has a fragment, including an empty one.
func (e Endpoint) HasFragment() bool { return e.fragment }

// Port returns the explicit port without leading zeros, or the default port of
// the scheme.
func (e Endpoint) Port() string {
	if port := strings.TrimLeft(e.url.Port(), "0"); port != "" {
		return port
	}
	if e.Secure() {
		return portHTTPS
	}
	return portHTTP
}

// IsOrigin reports whether the endpoint has no path other than "/", no query,
// and no fragment.
func (e Endpoint) IsOrigin() bool {
	path := e.url.EscapedPath()
	return (path == "" || path == "/") && !e.HasQuery() && !e.HasFragment()
}

func (e Endpoint) Origin() Origin {
	return Origin{scheme: e.url.Scheme, host: e.url.Hostname(), port: e.Port()}
}

func (o Origin) ValidateRequest(request *http.Request) error {
	return Origins{o}.ValidateRequest(request)
}

func (o Origin) unauthorized() error {
	return fmt.Errorf("%w: %s", ErrOriginNotAllowed, o)
}

// Destination decides which requests a client may send.
type Destination interface {
	// ValidateRequest returns an [ErrOriginNotAllowed] unless the URL and the
	// Host of request name the same allowed origin.
	ValidateRequest(request *http.Request) error
}

// Origins is a [Destination] that allows its elements.
type Origins []Origin

func (o Origins) ValidateRequest(request *http.Request) error {
	return authorize(request, func(origin Origin) bool { return slices.Contains(o, origin) })
}

// Namespace is a [Destination] that allows its Origins, and Domain with every
// host under it over HTTPS on port 443. Domain is lowercase; an empty one adds
// no host.
type Namespace struct {
	Origins Origins
	Domain  string
}

func (n Namespace) Contains(origin Origin) bool {
	if slices.Contains(n.Origins, origin) {
		return true
	}
	subdomain, under := strings.CutSuffix(origin.host, n.Domain)
	return under && n.Domain != "" && (subdomain == "" || strings.HasSuffix(subdomain, ".")) &&
		origin.scheme == schemeHTTPS && origin.port == portHTTPS
}

func (n Namespace) ValidateRequest(request *http.Request) error {
	return authorize(request, n.Contains)
}

func authorize(request *http.Request, allowed func(Origin) bool) error {
	if request == nil {
		return fmt.Errorf("%w: request is nil", ErrOriginNotAllowed)
	}
	destination, err := NewOrigin(request.URL)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrOriginNotAllowed, err)
	}
	if !allowed(destination) {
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
