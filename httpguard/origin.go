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

// ErrOriginNotAllowed prevents an API credential or request body from reaching
// an origin other than the one configured by its owner.
var ErrOriginNotAllowed = errors.New("httpguard: request origin is not authorized")

// Origin is an immutable HTTP origin. Equality includes the scheme, the
// canonical host, and the effective port; its zero value authorizes no
// requests.
type Origin struct {
	scheme string
	host   string
	port   string
}

// String returns the origin with its effective port, as scheme://host:port.
func (o Origin) String() string {
	return o.scheme + "://" + net.JoinHostPort(o.host, o.port)
}

// NewOrigin takes the origin of an absolute, hierarchical HTTP(S) URL. Its
// path, query, and fragment name a resource and do not affect the origin.
func NewOrigin(endpoint *url.URL) (Origin, error) {
	admitted, err := NewEndpoint(endpoint)
	if err != nil {
		return Origin{}, err
	}
	return admitted.Origin(), nil
}

// ParseOrigin admits a configured origin: an endpoint with no path beyond "/",
// query, or fragment, so a value that names a resource cannot be mistaken for
// the authority it grants.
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

// ParseOrigins admits a configured set of origins, each as [ParseOrigin] does.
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

// ParseBaseURL admits a configured API base URL: an endpoint with an optional
// base path. A query or fragment cannot prefix the resource paths appended to
// it.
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

// Endpoint is an admitted absolute HTTP(S) URL. User information would carry
// a credential the endpoint does not own, so it is refused; the host is
// canonical, so two spellings of one authority compare equal.
type Endpoint struct {
	url url.URL
	// url.URL drops an empty fragment, which still ends the resource path.
	fragment bool
}

// ParseEndpoint admits raw. Errors never include raw, which may carry
// credentials.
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

// NewEndpoint admits an already parsed URL. Only hierarchical URLs are
// admitted, so Opaque cannot replace the checked authority on the wire.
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
	// Match net/http's ASCII admission; IDNA would reject existing internal
	// names with underscores even though the transport accepts them.
	if strings.ContainsFunc(host, func(char rune) bool { return char > unicode.MaxASCII }) {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return "", fmt.Errorf("hostname: %w", err)
		}
		host = ascii
	}
	return strings.ToLower(host), nil
}

// URL returns a copy, so a caller cannot change the admitted endpoint.
func (e Endpoint) URL() *url.URL {
	clone := e.url
	return &clone
}

// CanonicalBase keeps escaped path separators distinct because proxies may
// route them differently.
func (e Endpoint) CanonicalBase() string {
	origin := e.Origin()
	path := e.url.JoinPath()
	base := url.URL{Scheme: origin.scheme, Host: net.JoinHostPort(origin.host, origin.port), Path: path.Path, RawPath: path.RawPath}
	return strings.TrimRight(base.String(), "/")
}

// String returns the URL with its canonical host.
func (e Endpoint) String() string { return e.url.String() }

// Secure reports whether the endpoint uses HTTPS.
func (e Endpoint) Secure() bool { return e.url.Scheme == schemeHTTPS }

// Loopback reports whether the endpoint names this machine, as localhost or a
// loopback IP address, so plain HTTP to it does not cross a network.
func (e Endpoint) Loopback() bool {
	return e.url.Hostname() == localhostName || e.LoopbackIP()
}

// LoopbackIP reports whether the host is a loopback IP address without a zone.
// A listener that must stay on this machine needs it, because a name such as
// localhost depends on resolution.
func (e Endpoint) LoopbackIP() bool {
	address, err := netip.ParseAddr(e.url.Hostname())
	return err == nil && address.Zone() == "" && address.IsLoopback()
}

// HasQuery reports whether the URL has a query, including an empty one.
func (e Endpoint) HasQuery() bool { return e.url.RawQuery != "" || e.url.ForceQuery }

// HasFragment reports whether the URL has a fragment, including an empty one.
func (e Endpoint) HasFragment() bool { return e.fragment }

// Port returns the effective port: the explicit one without leading zeros, or
// the scheme's default.
func (e Endpoint) Port() string {
	if port := strings.TrimLeft(e.url.Port(), "0"); port != "" {
		return port
	}
	if e.Secure() {
		return portHTTPS
	}
	return portHTTP
}

// IsOrigin reports whether the endpoint names only an authority, with no path
// beyond "/", query, or fragment.
func (e Endpoint) IsOrigin() bool {
	path := e.url.EscapedPath()
	return (path == "" || path == "/") && !e.HasQuery() && !e.HasFragment()
}

// Origin returns the origin the endpoint belongs to.
func (e Endpoint) Origin() Origin {
	return Origin{scheme: e.url.Scheme, host: e.url.Hostname(), port: e.Port()}
}

// ValidateRequest checks both the destination URL and the authority sent on the
// wire, because Request.Host can override URL.Host without changing the URL.
func (o Origin) ValidateRequest(request *http.Request) error {
	return Origins{o}.ValidateRequest(request)
}

func (o Origin) unauthorized() error {
	return fmt.Errorf("%w: %s", ErrOriginNotAllowed, o)
}

// Destination authorizes the target of one request, including the authority
// written to the wire. [Origins] is a fixed set, and a [Namespace] adds the hosts
// a provider creates under its own domain.
type Destination interface {
	ValidateRequest(request *http.Request) error
}

// Origins is a set of authorized origins. A request is authorized when its
// destination, including the authority written to the wire, is one of them.
type Origins []Origin

// ValidateRequest returns ErrOriginNotAllowed unless both the request URL and
// the authority written to the wire are origins in the set.
func (o Origins) ValidateRequest(request *http.Request) error {
	return authorize(request, func(origin Origin) bool { return slices.Contains(o, origin) })
}

// Namespace is a set of origins together with every host under one DNS domain,
// reached over HTTPS on the standard port. Domain is lowercase; an empty one
// adds no host.
type Namespace struct {
	Origins Origins
	Domain  string
}

// Contains reports whether origin belongs to the namespace.
func (n Namespace) Contains(origin Origin) bool {
	if slices.Contains(n.Origins, origin) {
		return true
	}
	subdomain, under := strings.CutSuffix(origin.host, n.Domain)
	return under && n.Domain != "" && (subdomain == "" || strings.HasSuffix(subdomain, ".")) &&
		origin.scheme == schemeHTTPS && origin.port == portHTTPS
}

// ValidateRequest returns ErrOriginNotAllowed unless both the request URL and
// the authority written to the wire belong to the namespace as one origin.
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
