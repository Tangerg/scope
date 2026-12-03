package a2a

import (
	"fmt"
	"net/url"
	"slices"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/Tangerg/scope/httpguard"
)

type endpointOriginPolicy struct {
	card       httpguard.Endpoint
	rpcOrigins httpguard.Origins
}

func newEndpointOriginPolicy(cardURL string, allowedRPCOrigins []string) (endpointOriginPolicy, error) {
	if cardURL == "" {
		return endpointOriginPolicy{}, ErrEmptyCardURL
	}
	card, err := httpguard.ParseEndpoint(cardURL)
	if err != nil {
		return endpointOriginPolicy{}, fmt.Errorf("%w: %w", ErrInvalidCardURL, err)
	}
	policy := endpointOriginPolicy{
		card:       card,
		rpcOrigins: httpguard.Origins{card.Origin()},
	}
	for _, rawOrigin := range allowedRPCOrigins {
		origin, err := httpguard.ParseOrigin(rawOrigin)
		if err != nil {
			return endpointOriginPolicy{}, fmt.Errorf("%w: %w", ErrInvalidRPCOrigin, err)
		}
		if !slices.Contains(policy.rpcOrigins, origin) {
			policy.rpcOrigins = append(policy.rpcOrigins, origin)
		}
	}
	return policy, nil
}

func (e endpointOriginPolicy) route(iface *sdka2a.AgentInterface) (*url.URL, error) {
	if iface == nil {
		return nil, ErrInvalidCard
	}
	switch iface.ProtocolBinding {
	case sdka2a.TransportProtocolJSONRPC, sdka2a.TransportProtocolHTTPJSON:
	default:
		return nil, nil
	}
	endpoint, err := httpguard.ParseEndpoint(iface.URL)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidCard, err)
	}
	if endpoint.HasFragment() {
		return nil, ErrInvalidCard
	}
	if !slices.Contains(e.rpcOrigins, endpoint.Origin()) {
		return nil, httpguard.ErrOriginNotAllowed
	}
	u := endpoint.URL()
	if iface.ProtocolBinding == sdka2a.TransportProtocolHTTPJSON {
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil || query.Has("historyLength") {
			return nil, ErrInvalidRPCInterface
		}
	}
	return u, nil
}
