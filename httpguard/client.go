package httpguard

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

type Config struct {
	// HTTPClient is the client to copy. Nil, or a nil Transport in it, selects
	// [http.DefaultTransport].
	HTTPClient *http.Client
	BaseURL    string
	// ResponseHeaderTimeout bounds the wait for response headers when
	// HTTPClient is nil. It does not bound the body.
	ResponseHeaderTimeout time.Duration
	// RejectRedirects returns a redirect within the origin as the response
	// instead of following it.
	RejectRedirects bool
}

// New returns a copy of config.HTTPClient whose requests and redirects reach
// only the origin of config.BaseURL, which must satisfy [ParseBaseURL]. The
// copy shares the transport and the cookie jar. The redirect policy of
// HTTPClient runs before the origin check.
func New(_ context.Context, config Config) (*http.Client, error) {
	endpoint, err := ParseBaseURL(config.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("httpguard: invalid API endpoint: %w", err)
	}
	owned := copyClient(config.HTTPClient)
	if config.HTTPClient == nil && config.ResponseHeaderTimeout > 0 {
		if standard, ok := http.DefaultTransport.(*http.Transport); ok {
			transport := standard.Clone()
			transport.ResponseHeaderTimeout = config.ResponseHeaderTimeout
			owned.Transport = transport
		}
	}
	restriction{allowed: Origins{endpoint.Origin()}, rejectRedirects: config.RejectRedirects}.apply(owned)
	return owned, nil
}
