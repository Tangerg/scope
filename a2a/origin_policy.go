package a2a

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/Tangerg/scope/httpguard"
)

type endpointOriginPolicy struct {
	cardOrigins httpguard.Origins
	rpcOrigins  httpguard.Origins
}

func newEndpointOriginPolicy(cardURL string, allowedRPCOrigins []string) (endpointOriginPolicy, error) {
	if cardURL == "" {
		return endpointOriginPolicy{}, ErrEmptyCardURL
	}
	cardOrigin, err := originFromURLString(cardURL)
	if err != nil {
		return endpointOriginPolicy{}, fmt.Errorf("%w: %w", ErrInvalidCardURL, err)
	}
	policy := endpointOriginPolicy{
		cardOrigins: httpguard.Origins{cardOrigin},
		rpcOrigins:  httpguard.Origins{cardOrigin},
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
	u, err := url.Parse(iface.URL)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidCard, err)
	}
	if strings.ContainsRune(iface.URL, '#') {
		return nil, ErrInvalidCard
	}
	origin, err := httpguard.NewOrigin(u)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidCard, err)
	}
	if !slices.Contains(e.rpcOrigins, origin) {
		return nil, httpguard.ErrOriginNotAllowed
	}
	if iface.ProtocolBinding == sdka2a.TransportProtocolHTTPJSON {
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil || query.Has("historyLength") {
			return nil, ErrInvalidRPCInterface
		}
	}
	return u, nil
}

func originFromURLString(rawURL string) (httpguard.Origin, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return httpguard.Origin{}, fmt.Errorf("parse URL: %w", err)
	}
	return httpguard.NewOrigin(u)
}
