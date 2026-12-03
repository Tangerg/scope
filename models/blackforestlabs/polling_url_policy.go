package blackforestlabs

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/Tangerg/scope/httpguard"
)

const (
	providerSchemeHTTPS = "https"
	providerDomain      = "bfl.ai"
	providerHTTPSPort   = "443"
)

// Regional polling may carry API credentials only within the provider's
// namespace or the explicitly configured API origin.
type pollingURLPolicy struct {
	configuredOrigin httpguard.Origin
}

func (p pollingURLPolicy) parse(raw string) (*url.URL, error) {
	endpoint, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if _, admissionErr := p.origin(endpoint); admissionErr != nil {
		return nil, admissionErr
	}
	return endpoint, nil
}

func (p pollingURLPolicy) origin(endpoint *url.URL) (httpguard.Origin, error) {
	origin, err := httpguard.NewOrigin(endpoint)
	if err != nil {
		return httpguard.Origin{}, err
	}
	if origin == p.configuredOrigin {
		return origin, nil
	}
	if !isRegionalProviderURL(endpoint) {
		return httpguard.Origin{}, fmt.Errorf("%w: blackforestlabs: URL is outside the configured origin or official provider namespace: %s", httpguard.ErrOriginNotAllowed, endpoint)
	}
	return origin, nil
}

func isRegionalProviderURL(endpoint *url.URL) bool {
	hostname := strings.ToLower(endpoint.Hostname())
	return endpoint.Scheme == providerSchemeHTTPS &&
		(endpoint.Port() == "" || endpoint.Port() == providerHTTPSPort) &&
		(hostname == providerDomain || strings.HasSuffix(hostname, "."+providerDomain))
}
