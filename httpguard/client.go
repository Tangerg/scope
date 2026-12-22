package httpguard

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

type Config struct {
	// A nil Transport, including a typed nil, uses http.DefaultTransport.
	HTTPClient *http.Client
	BaseURL    string
	// ResponseHeaderTimeout bounds the wait for response headers when HTTPClient
	// is nil. It never bounds a body, which may stream for as long as it likes. A
	// host's own client keeps the limits the host chose.
	ResponseHeaderTimeout time.Duration
	// RejectRedirects binds resource-scoped requests to the original URL, even
	// when a same-origin server redirects to a different tenant or resource.
	RejectRedirects bool
}

// New copies the client value before applying origin restrictions, so SDK
// initialization and redirect policy changes cannot mutate the host's client.
// The host retains ownership of the shared transport and cookie jar. Its
// redirect policy runs before the final destination and authority checks.
func New(_ context.Context, config Config) (*http.Client, error) {
	endpoint, err := ParseBaseURL(config.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("httpguard: invalid API endpoint: %w", err)
	}
	origin, err := NewOrigin(endpoint)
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
	restriction{allowed: Origins{origin}, rejectRedirects: config.RejectRedirects}.apply(owned)
	return owned, nil
}
