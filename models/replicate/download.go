package replicate

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/Tangerg/scope/httpguard"
)

type outputPolicy struct {
	apiOrigin httpguard.Origin
}

func (o outputPolicy) originFor(endpoint *url.URL) (httpguard.Origin, error) {
	origin, err := httpguard.NewOrigin(endpoint)
	if err != nil {
		return httpguard.Origin{}, fmt.Errorf("replicate: invalid output URL: %w: %w", httpguard.ErrOriginNotAllowed, err)
	}
	if origin == o.apiOrigin {
		return origin, nil
	}
	host := strings.ToLower(endpoint.Hostname())
	if host != deliveryHost && !strings.HasSuffix(host, deliverySubdomainSuffix) {
		return httpguard.Origin{}, fmt.Errorf("replicate: untrusted output host %q: %w", host, httpguard.ErrOriginNotAllowed)
	}
	delivery, err := httpguard.NewOrigin(&url.URL{Scheme: schemeHTTPS, Host: host})
	if err != nil {
		return httpguard.Origin{}, fmt.Errorf("replicate: invalid delivery origin: %w", err)
	}
	if origin != delivery {
		return httpguard.Origin{}, fmt.Errorf("replicate: output URL must use HTTPS on the standard port: %w", httpguard.ErrOriginNotAllowed)
	}
	return origin, nil
}

// ValidateRequest makes the policy the delivery client's destination: the API
// origin, or an HTTPS Replicate delivery host.
func (o outputPolicy) ValidateRequest(request *http.Request) error {
	if request == nil {
		return fmt.Errorf("replicate: nil output request: %w", httpguard.ErrOriginNotAllowed)
	}
	origin, err := o.originFor(request.URL)
	if err != nil {
		return err
	}
	return origin.ValidateRequest(request)
}
