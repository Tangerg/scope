package httpguard

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/samber/lo"
)

// Restrict returns a copy of client whose requests and redirects reach only the
// allowed origins. The copy shares the transport and the cookie jar. A nil
// client selects the default transport.
func Restrict(client *http.Client, allowed Origins) (*http.Client, error) {
	if len(allowed) == 0 || slices.Contains(allowed, Origin{}) {
		return nil, errors.New("httpguard: restriction requires at least one valid origin")
	}
	owned := copyClient(client)
	restriction{allowed: slices.Clone(allowed)}.apply(owned)
	return owned, nil
}

// DeliveryConfig configures a client that downloads from URLs in a provider's
// responses.
type DeliveryConfig struct {
	HTTPClient *http.Client
	// Destination checks every request and redirect, and is required.
	Destination Destination
	// CredentialOrigin is the only origin that still receives credentials. The
	// zero value strips them from every request.
	CredentialOrigin Origin
	// CredentialHeaders names headers to strip in addition to the conventional
	// ones.
	CredentialHeaders []string
}

// NewDeliveryClient returns a copy of config.HTTPClient that has no cookie jar,
// reaches only config.Destination, never follows a redirect from HTTPS to HTTP,
// and sends credentials only to config.CredentialOrigin.
func NewDeliveryClient(config DeliveryConfig) (*http.Client, error) {
	if lo.IsNil(config.Destination) {
		return nil, errors.New("httpguard: delivery requires a destination policy")
	}
	owned := copyClient(config.HTTPClient)
	owned.Jar = nil
	restriction{
		allowed:         config.Destination,
		refuseDowngrade: true,
		credentials:     &credentialPolicy{keep: config.CredentialOrigin, headers: slices.Concat(credentialHeaders, config.CredentialHeaders)},
	}.apply(owned)
	return owned, nil
}

func copyClient(client *http.Client) *http.Client {
	owned := &http.Client{}
	if client != nil {
		*owned = *client
	}
	return owned
}

type restriction struct {
	allowed         Destination
	rejectRedirects bool
	refuseDowngrade bool
	credentials     *credentialPolicy
}

func (r restriction) apply(client *http.Client) {
	transport := client.Transport
	if lo.IsNil(transport) {
		transport = http.DefaultTransport
	}
	client.Transport = &destinationTransport{next: transport, restriction: r}
	previous := client.CheckRedirect
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) >= maxHTTPRedirects {
			return fmt.Errorf("httpguard: stopped after %d redirects", maxHTTPRedirects)
		}
		if previous != nil {
			if err := previous(request, via); err != nil {
				return err
			}
		}
		if r.refuseDowngrade && len(via) > 0 && via[len(via)-1].URL.Scheme == schemeHTTPS && request.URL.Scheme != schemeHTTPS {
			return fmt.Errorf("%w: redirect downgrades HTTPS", ErrOriginNotAllowed)
		}
		if err := r.allowed.ValidateRequest(request); err != nil {
			return err
		}
		if r.rejectRedirects {
			return http.ErrUseLastResponse
		}
		return nil
	}
}

type destinationTransport struct {
	next        http.RoundTripper
	restriction restriction
}

func (d *destinationTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if err := d.restriction.allowed.ValidateRequest(request); err != nil {
		return nil, refuse(request, err)
	}
	if d.restriction.credentials != nil {
		request = d.restriction.credentials.strip(request)
	}
	return d.next.RoundTrip(request)
}

// An [http.RoundTripper] closes the body of a request that it does not send.
func refuse(request *http.Request, err error) error {
	if request != nil && request.Body != nil {
		err = errors.Join(err, request.Body.Close())
	}
	return err
}

func (d *destinationTransport) CloseIdleConnections() {
	if closer, ok := d.next.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

type credentialPolicy struct {
	keep    Origin
	headers []string
}

func (c *credentialPolicy) strip(request *http.Request) *http.Request {
	if c.keep != (Origin{}) && c.keep.ValidateRequest(request) == nil {
		return request
	}
	stripped := request.Clone(request.Context())
	for _, header := range c.headers {
		stripped.Header.Del(header)
	}
	return stripped
}
