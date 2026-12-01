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

	"github.com/Tangerg/scope/core/httpclient"
	toolcontract "github.com/Tangerg/scope/core/tool"
)

// ToolConcurrencyPolicy supplies a Host classifier for calls from one model
// response. Its result follows the scheduling contract of
// [github.com/Tangerg/scope/agent/interaction.ConcurrentTool].
// The adapter does not serialize direct Tool.Call invocations.
// The invocation has passed schema validation. The callback must be
// deterministic, side-effect-free, and safe for concurrent use and replay.
// It must not capture a Tool, client, or execution backend; schedulers retain
// this declaration independently of the endpoint's execution lifetime.
type ToolConcurrencyPolicy func(toolcontract.Invocation) (key string, concurrent bool)

// Endpoint describes one remote A2A agent to expose as a chat tool. Its zero
// policy keeps discovery and RPC traffic on CardURL's origin.
type Endpoint struct {
	// Name overrides the model-visible tool name. Empty derives it from the
	// resolved AgentCard.
	Name string

	// CardURL is the absolute HTTP(S) AgentCard URL.
	CardURL string

	// ContinuationIdentity is the Host's stable, non-secret identity for the
	// endpoint's principal and execution revision. Reuse it across reconstruction
	// only while both remain the same. Empty confines continuations to this
	// ToolSet's lifetime; HTTPClient credentials cannot establish durable identity.
	ContinuationIdentity string

	// HTTPClient serves card resolution and RPC calls. Nil uses
	// http.DefaultClient. The caller retains ownership; a restricted shallow
	// copy is used internally.
	HTTPClient *http.Client

	// CardTimeout bounds AgentCard resolution only. Zero selects 30 seconds; it
	// does not impose a timeout on long-running agent RPC calls.
	CardTimeout time.Duration

	// CardMaxBytes bounds the decoded AgentCard response body before parsing.
	// Zero selects 1 MiB. Excess data returns an *http.MaxBytesError, even if a
	// valid card precedes it. This limit does not apply to RPC responses.
	CardMaxBytes int64

	// AllowedRPCOrigins adds trusted RPC origins beyond CardURL's own origin.
	// Entries use the exact "scheme://host[:port]" form. Empty prevents an
	// AgentCard from redirecting calls to another origin.
	AllowedRPCOrigins []string

	// ConcurrencyPolicy belongs to the host because distinct remote task IDs do
	// not establish resource independence. Nil supplies no overlap declaration.
	ConcurrencyPolicy ToolConcurrencyPolicy

	// Effect is the host's replay guarantee for this endpoint. A message ID or
	// task ID alone does not prove durable deduplication; the default is unsafe.
	Effect toolcontract.Effect
}

const (
	defaultCardTimeout        = 30 * time.Second
	defaultCardMaxBytes int64 = 1 << 20
)

// Resolve fetches the card on its configured origin with the card timeout and
// decoded-body limit. Its advertised RPC interfaces still require admission.
func (endpoint Endpoint) Resolve(ctx context.Context) (*sdka2a.AgentCard, error) {
	policy, err := newEndpointOriginPolicy(endpoint.CardURL, endpoint.AllowedRPCOrigins)
	if err != nil {
		return nil, err
	}
	return endpoint.resolve(ctx, policy)
}

func (endpoint Endpoint) resolve(ctx context.Context, policy endpointOriginPolicy) (*sdka2a.AgentCard, error) {
	if endpoint.CardTimeout < 0 {
		return nil, ErrInvalidCardTimeout
	}
	if endpoint.CardMaxBytes < 0 {
		return nil, ErrInvalidCardMaxBytes
	}
	cardClient, err := httpclient.Restrict(endpoint.HTTPClient, policy.cardOrigins)
	if err != nil {
		return nil, err
	}
	cardMaxBytes := endpoint.CardMaxBytes
	if cardMaxBytes == 0 {
		cardMaxBytes = defaultCardMaxBytes
	}
	cardClient.Transport = &cardRoundTripper{base: cardClient.Transport, maxBytes: cardMaxBytes}

	cardTimeout := endpoint.CardTimeout
	if cardTimeout == 0 {
		cardTimeout = defaultCardTimeout
	}
	resolveCtx, cancelResolve := context.WithTimeout(ctx, cardTimeout)
	defer cancelResolve()
	resolver := agentcard.NewResolver(cardClient)
	card, err := resolver.Resolve(resolveCtx, endpoint.CardURL)
	if err != nil {
		return nil, fmt.Errorf("a2a: resolve agent card: %w", err)
	}
	if card == nil {
		return nil, ErrNilCard
	}
	return card, nil
}

// Connect selects from the offered interfaces and returns the exact binding
// (including tenant, transport version and URL) to persist with a task. Pass
// only that binding to reconnect without consulting a changed AgentCard.
// RPC redirects cannot replace a task's admitted endpoint.
func (endpoint Endpoint) Connect(ctx context.Context, offered ...*sdka2a.AgentInterface) (*a2aclient.Client, sdka2a.AgentInterface, error) {
	policy, err := newEndpointOriginPolicy(endpoint.CardURL, endpoint.AllowedRPCOrigins)
	if err != nil {
		return nil, sdka2a.AgentInterface{}, err
	}
	return endpoint.open(ctx, policy, offered, nil)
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

func (endpoint Endpoint) open(ctx context.Context, policy endpointOriginPolicy, offered []*sdka2a.AgentInterface, card *sdka2a.AgentCard) (*a2aclient.Client, sdka2a.AgentInterface, error) {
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
	rpc, err := httpclient.Restrict(endpoint.HTTPClient, policy.rpcOrigins)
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
		if iface.ProtocolBinding == sdka2a.TransportProtocolJSONRPC {
			return a2aclient.NewJSONRPCTransport(iface.URL, rpc), nil
		}
		route := routes[iface]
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
