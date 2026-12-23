package a2a

import (
	"context"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/httpguard"
)

type ServerConfig struct {
	Agent Agent

	// Card is required. It must offer one interface: JSON-RPC in the protocol
	// version of the SDK, at an HTTP(S) URL whose path becomes the route of the
	// requests. It must declare neither push notifications nor an extended
	// agent card, and no mode but text/plain. NewHTTPHandler copies it.
	Card *sdka2a.AgentCard

	// TaskStore keeps the tasks and is required. The in-memory store of the SDK
	// never removes one.
	TaskStore taskstore.Store

	// MaxRequestBytes limits the body of one request. Zero selects a default.
	MaxRequestBytes int64
}

type ProtocolServerConfig struct {
	// Card must satisfy [ServerConfig.Card], but may declare any mode that
	// Handler supports.
	Card *sdka2a.AgentCard

	Handler a2asrv.RequestHandler

	// MaxRequestBytes limits the body of one request. Zero selects a default.
	MaxRequestBytes int64
}

const defaultMaxRequestBytes int64 = 4 << 20

// NewHTTPHandler returns a handler that serves the agent card at its well-known
// path and answers JSON-RPC requests with config.Agent.
func NewHTTPHandler(config ServerConfig) (http.Handler, error) {
	exec, err := newExecutor(config.Agent)
	if err != nil {
		return nil, err
	}
	if config.Card == nil {
		return nil, ErrNilCard
	}
	if lo.IsNil(config.TaskStore) {
		return nil, ErrNilTaskStore
	}
	return serveProtocol(config.Card, config.MaxRequestBytes, func(card *sdka2a.AgentCard) (a2asrv.RequestHandler, error) {
		enforcer, enforcerErr := a2asrv.NewAgentCardEnforcer(card)
		if enforcerErr != nil {
			return nil, fmt.Errorf("%w %q: %w", ErrInvalidCard, card.Name, enforcerErr)
		}
		if err := (textProjection{}).validateCard(card); err != nil {
			return nil, err
		}
		return a2asrv.NewHandler(exec,
			a2asrv.WithCallInterceptors(enforcer),
			a2asrv.WithTaskStore(config.TaskStore),
			// The SDK's default worker recovery formats private panic values into logs.
			a2asrv.WithExecutionPanicHandler(func(any) error { return sdka2a.ErrInternalError }),
		), nil
	})
}

// NewProtocolHTTPHandler is like [NewHTTPHandler], but passes the requests to
// config.Handler.
func NewProtocolHTTPHandler(config ProtocolServerConfig) (http.Handler, error) {
	if lo.IsNil(config.Handler) {
		return nil, ErrNilProtocolHandler
	}
	return serveProtocol(config.Card, config.MaxRequestBytes, func(*sdka2a.AgentCard) (a2asrv.RequestHandler, error) {
		return config.Handler, nil
	})
}

func serveProtocol(source *sdka2a.AgentCard, maxRequestBytes int64, bind func(*sdka2a.AgentCard) (a2asrv.RequestHandler, error)) (http.Handler, error) {
	if source == nil {
		return nil, ErrNilCard
	}
	switch {
	case maxRequestBytes < 0:
		return nil, ErrInvalidMaxRequestBytes
	case maxRequestBytes == 0:
		maxRequestBytes = defaultMaxRequestBytes
	}
	card, encoded, err := freezeCard(source)
	if err != nil {
		return nil, err
	}
	if err = validateServedCapabilities(card); err != nil {
		return nil, err
	}
	rpcPath, err := serverRPCPath(card)
	if err != nil {
		return nil, err
	}
	requestHandler, err := bind(card)
	if err != nil {
		return nil, err
	}
	cardHandler := a2asrv.NewAgentCardHandler(staticAgentCard{card: card, encoded: encoded})

	rpcHandler := http.MaxBytesHandler(a2asrv.NewJSONRPCHandler(&a2asrv.InterceptedHandler{
		Handler: requestHandler, Interceptors: []a2asrv.CallInterceptor{protocolErrors{}},
	}), maxRequestBytes)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case a2asrv.WellKnownAgentCardPath:
			cardHandler.ServeHTTP(w, r)
		case rpcPath:
			rpcHandler.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}), nil
}

func validateServedCapabilities(card *sdka2a.AgentCard) error {
	switch {
	case card.Capabilities.PushNotifications:
		return fmt.Errorf("%w %q: push notifications are not supported", ErrInvalidCard, card.Name)
	case card.Capabilities.ExtendedAgentCard:
		return fmt.Errorf("%w %q: an extended agent card is not supported", ErrInvalidCard, card.Name)
	default:
		return nil
	}
}

func freezeCard(card *sdka2a.AgentCard) (*sdka2a.AgentCard, []byte, error) {
	encoded, err := jsonv2.Marshal(card)
	if err != nil {
		return nil, nil, fmt.Errorf("%w %q: encode: %w", ErrInvalidCard, card.Name, err)
	}
	owned := new(sdka2a.AgentCard)
	if err := jsonv2.Unmarshal(encoded, owned); err != nil {
		return nil, nil, fmt.Errorf("%w %q: decode: %w", ErrInvalidCard, card.Name, err)
	}
	return owned, encoded, nil
}

type staticAgentCard struct {
	card    *sdka2a.AgentCard
	encoded []byte
}

func (s staticAgentCard) Card(context.Context) (*sdka2a.AgentCard, error) { return s.card, nil }

func (s staticAgentCard) CardJSON(context.Context) ([]byte, error) { return s.encoded, nil }

func serverRPCPath(card *sdka2a.AgentCard) (string, error) {
	iface, err := servedRPCInterface(card)
	if err != nil {
		return "", err
	}
	endpoint, err := httpguard.ParseBaseURL(iface.URL)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidRPCInterface, err)
	}
	path := endpoint.URL().Path
	if path == "" || path == a2asrv.WellKnownAgentCardPath {
		return "", fmt.Errorf("%w: URL requires a distinct RPC path", ErrInvalidRPCInterface)
	}
	return path, nil
}

func servedRPCInterface(card *sdka2a.AgentCard) (*sdka2a.AgentInterface, error) {
	errServed := fmt.Errorf("%w: exactly one JSON-RPC interface using protocol %s is required", ErrInvalidRPCInterface, sdka2a.Version)
	if len(card.SupportedInterfaces) != 1 {
		return nil, errServed
	}
	iface := card.SupportedInterfaces[0]
	if iface == nil || iface.ProtocolBinding != sdka2a.TransportProtocolJSONRPC || iface.ProtocolVersion != sdka2a.Version {
		return nil, errServed
	}
	return iface, nil
}
