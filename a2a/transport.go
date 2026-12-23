package a2a

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/httpguard"
)

// ToolConcurrencyPolicy is the policy of a
// [github.com/Tangerg/scope/agent/interaction.ConcurrentTool].
type ToolConcurrencyPolicy func(toolcontract.Invocation) (key string, concurrent bool)

// Endpoint is a remote agent. Requests go to the origin of CardURL only, unless
// AllowedRPCOrigins adds others.
type Endpoint struct {
	// Name is the name of the tool. Empty derives it from the card.
	Name string

	// CardURL is the absolute HTTP(S) URL of the agent card itself.
	CardURL string

	// ContinuationIdentity identifies the principal and the revision behind the
	// endpoint. It must change when either does, and is not secret. Empty means
	// that only the same ToolSet can answer a question of the agent.
	ContinuationIdentity string

	// HTTPClient fetches the card and sends the requests, as a copy that is
	// limited to the allowed origins. Nil selects the default transport.
	HTTPClient *http.Client

	// CardTimeout limits fetching the card, not the calls. Zero selects a
	// default.
	CardTimeout time.Duration

	// CardMaxBytes limits the size of the card, not of other responses. A
	// larger card is an [http.MaxBytesError]. Zero selects a default.
	CardMaxBytes int64

	// AllowedRPCOrigins are more origins that the card may send requests to,
	// each as scheme://host[:port].
	AllowedRPCOrigins []string

	ConcurrencyPolicy ToolConcurrencyPolicy

	// Effect states what replaying a call does. That a call repeats its message
	// ID or task ID does not make it idempotent.
	Effect toolcontract.Effect
}

const (
	defaultCardTimeout        = 30 * time.Second
	defaultCardMaxBytes int64 = 1 << 20
)

// Resolve fetches the card. It does not check the interfaces that the card
// offers.
func (e Endpoint) Resolve(ctx context.Context) (*sdka2a.AgentCard, error) {
	policy, err := newEndpointOriginPolicy(e.CardURL, e.AllowedRPCOrigins)
	if err != nil {
		return nil, err
	}
	return e.resolve(ctx, policy)
}

func (e Endpoint) resolve(ctx context.Context, policy endpointOriginPolicy) (*sdka2a.AgentCard, error) {
	if e.CardTimeout < 0 {
		return nil, ErrInvalidCardTimeout
	}
	if e.CardMaxBytes < 0 {
		return nil, ErrInvalidCardMaxBytes
	}
	cardClient, err := httpguard.Restrict(e.HTTPClient, httpguard.Origins{policy.card.Origin()})
	if err != nil {
		return nil, err
	}
	cardMaxBytes := e.CardMaxBytes
	if cardMaxBytes == 0 {
		cardMaxBytes = defaultCardMaxBytes
	}
	cardClient.Transport = &cardRoundTripper{base: cardClient.Transport, maxBytes: cardMaxBytes}

	cardTimeout := e.CardTimeout
	if cardTimeout == 0 {
		cardTimeout = defaultCardTimeout
	}
	resolveCtx, cancelResolve := context.WithTimeout(ctx, cardTimeout)
	defer cancelResolve()
	resolver := agentcard.NewResolver(cardClient)
	card, err := resolver.Resolve(resolveCtx, policy.card.String())
	if err != nil {
		return nil, fmt.Errorf("a2a: resolve agent card: %w", err)
	}
	return card, nil
}

// Connect connects to one of the offered interfaces and returns that interface.
// To reach a task again, save the interface with it and offer only that one.
// The client does not follow redirects.
func (e Endpoint) Connect(ctx context.Context, offered ...*sdka2a.AgentInterface) (*a2aclient.Client, sdka2a.AgentInterface, error) {
	policy, err := newEndpointOriginPolicy(e.CardURL, e.AllowedRPCOrigins)
	if err != nil {
		return nil, sdka2a.AgentInterface{}, err
	}
	return e.open(ctx, policy, offered, nil)
}

func dial(ctx context.Context, endpoint Endpoint) (*a2aclient.Client, *sdka2a.AgentCard, error) {
	policy, err := newEndpointOriginPolicy(endpoint.CardURL, endpoint.AllowedRPCOrigins)
	if err != nil {
		return nil, nil, err
	}
	card, err := endpoint.resolve(ctx, policy)
	if err != nil {
		return nil, nil, err
	}
	client, _, err := endpoint.open(ctx, policy, card.SupportedInterfaces, card)
	return client, card, err
}

func (e Endpoint) open(ctx context.Context, policy endpointOriginPolicy, offered []*sdka2a.AgentInterface, card *sdka2a.AgentCard) (*a2aclient.Client, sdka2a.AgentInterface, error) {
	var selected sdka2a.AgentInterface
	var admitted []*sdka2a.AgentInterface
	routes := make(map[*sdka2a.AgentInterface]*url.URL)
	for _, iface := range offered {
		route, err := policy.route(iface)
		if err != nil && card != nil {
			return nil, selected, err
		}
		if route != nil {
			admitted = append(admitted, iface)
			routes[iface] = route
		}
	}
	if card != nil {
		if err := (textProjection{}).requireTextExchange(card); err != nil {
			return nil, selected, err
		}
	}
	if len(admitted) == 0 {
		return nil, selected, ErrInvalidRPCInterface
	}
	rpc, err := httpguard.Restrict(e.HTTPClient, policy.rpcOrigins)
	if err != nil {
		return nil, selected, err
	}
	config := a2aclient.Config{DisableTenantPropagation: true}
	if card == nil {
		rpc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	} else {
		config.AcceptedOutputModes = []string{MediaTypePlainText}
	}
	var gateway gatewayQuery
	factory := a2aclient.TransportFactoryFn(func(_ context.Context, _ *sdka2a.AgentCard, iface *sdka2a.AgentInterface) (a2aclient.Transport, error) {
		selected = *iface
		route := routes[iface]
		if iface.ProtocolBinding == sdka2a.TransportProtocolJSONRPC {
			return a2aclient.NewJSONRPCTransport(route.String(), rpc), nil
		}
		gateway.params = route.Query()
		return a2aclient.NewRESTTransport(route, rpc), nil
	})
	options := []a2aclient.FactoryOption{
		a2aclient.WithDefaultsDisabled(), a2aclient.WithConfig(config),
		a2aclient.WithTransport(sdka2a.TransportProtocolJSONRPC, factory),
		a2aclient.WithTransport(sdka2a.TransportProtocolHTTPJSON, factory),
		a2aclient.WithCallInterceptors(&gateway),
	}
	var client *a2aclient.Client
	if card == nil {
		client, err = a2aclient.NewFromEndpoints(ctx, admitted, options...)
	} else {
		client, err = a2aclient.NewFromCard(ctx, card, options...)
	}
	return client, selected, err
}

type gatewayQuery struct {
	a2aclient.PassthroughInterceptor
	params url.Values
}

func (g *gatewayQuery) Before(ctx context.Context, _ *a2aclient.Request) (context.Context, any, error) {
	// The REST transport replaces the base query with the operation's query.
	return a2aclient.AttachHTTPQueryParams(ctx, g.params), nil, nil
}

type cardRoundTripper struct {
	base     http.RoundTripper
	maxBytes int64
}

func (c *cardRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := c.base.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	response.Body = http.MaxBytesReader(nil, response.Body, c.maxBytes)
	return response, nil
}
