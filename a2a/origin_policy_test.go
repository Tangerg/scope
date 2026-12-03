package a2a

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/Tangerg/scope/httpguard"
)

func TestDialBoundsAgentCardResolution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := &cardTimeoutTransport{}
		const timeout = 20 * time.Millisecond
		start := time.Now()
		_, _, err := dial(t.Context(), Endpoint{
			CardURL: "https://agent.example", CardTimeout: timeout,
			HTTPClient: &http.Client{Transport: transport},
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("dial error = %v, want context deadline exceeded", err)
		}
		if !transport.started || time.Since(start) != timeout || t.Context().Err() != nil {
			t.Fatalf("resolution started=%t elapsed=%s parent error=%v", transport.started, time.Since(start), t.Context().Err())
		}
	})
}

type cardTimeoutTransport struct {
	started bool
}

func (c *cardTimeoutTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	c.started = true
	<-request.Context().Done()
	return nil, request.Context().Err()
}

func TestDialRejectsInvalidCardConfiguration(t *testing.T) {
	tests := []struct {
		name     string
		endpoint Endpoint
		want     error
	}{
		{name: "relative card URL", endpoint: Endpoint{CardURL: "/agent"}, want: ErrInvalidCardURL},
		{name: "non-HTTP card URL", endpoint: Endpoint{CardURL: "file:///tmp/card.json"}, want: ErrInvalidCardURL},
		{name: "negative timeout", endpoint: Endpoint{CardURL: "https://agent.example", CardTimeout: -time.Second}, want: ErrInvalidCardTimeout},
		{name: "negative size", endpoint: Endpoint{CardURL: "https://agent.example", CardMaxBytes: -1}, want: ErrInvalidCardMaxBytes},
		{name: "RPC origin with path", endpoint: Endpoint{CardURL: "https://agent.example", AllowedRPCOrigins: []string{"https://rpc.example/path"}}, want: ErrInvalidRPCOrigin},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := dial(t.Context(), test.endpoint)
			if !errors.Is(err, test.want) {
				t.Fatalf("dial error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestEndpointURLAdmissionPreservesCausesAndOmitsPrivateValues(t *testing.T) {
	const marker = "private-query-value"
	const invalid = "https://agent.example/%zz?token=" + marker
	card := serveAgentCard(t, testAgentCard(invalid))
	for _, test := range []struct {
		name     string
		endpoint Endpoint
		want     error
	}{
		{"card URL", Endpoint{CardURL: invalid}, ErrInvalidCardURL},
		{"RPC origin", Endpoint{CardURL: card.URL, AllowedRPCOrigins: []string{invalid}}, ErrInvalidRPCOrigin},
		{"supported interface", Endpoint{CardURL: card.URL}, ErrInvalidCard},
	} {
		t.Run(test.name, func(t *testing.T) {
			tools, err := OpenToolSet(t.Context(), test.endpoint)
			if tools != nil {
				if closeErr := tools.Close(); closeErr != nil {
					t.Error(closeErr)
				}
				t.Fatal("invalid endpoint opened a tool set")
			}
			var escape url.EscapeError
			if !errors.Is(err, test.want) || !errors.As(err, &escape) {
				t.Fatalf("error = %v, want %v and url.EscapeError", err, test.want)
			}
			if strings.Contains(err.Error(), marker) {
				t.Error("URL admission exposed the query in its diagnostic")
			}
		})
	}
}

func TestDialRejectsCrossOriginAgentCardRedirect(t *testing.T) {
	var targetHit atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		targetHit.Store(true)
	}))
	t.Cleanup(target.Close)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(source.Close)

	_, _, err := dial(t.Context(), Endpoint{CardURL: source.URL})
	if !errors.Is(err, httpguard.ErrOriginNotAllowed) {
		t.Fatalf("dial error = %v, want httpguard.ErrOriginNotAllowed", err)
	}
	if targetHit.Load() {
		t.Fatal("cross-origin Agent Card redirect reached target")
	}
}

func TestDialRequiresExplicitTrustForCrossOriginRPC(t *testing.T) {
	rpc := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(rpc.Close)
	card := testAgentCard(rpc.URL)
	cardServer := serveAgentCard(t, card)

	_, _, err := dial(t.Context(), Endpoint{CardURL: cardServer.URL})
	if !errors.Is(err, httpguard.ErrOriginNotAllowed) {
		t.Fatalf("strict dial error = %v, want httpguard.ErrOriginNotAllowed", err)
	}

	client, _, err := dial(t.Context(), Endpoint{CardURL: cardServer.URL, AllowedRPCOrigins: []string{rpc.URL}})
	if err != nil {
		t.Fatalf("explicitly trusted dial: %v", err)
	}
	if err := client.Destroy(); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
}

func TestRestrictedHTTPClientDoesNotMutateCallerClient(t *testing.T) {
	var redirectCalls atomic.Int32
	base := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		redirectCalls.Add(1)
		return nil
	}}
	policy, err := newEndpointOriginPolicy("https://agent.example", nil)
	if err != nil {
		t.Fatalf("newEndpointOriginPolicy: %v", err)
	}
	restricted := mustRestrict(t, httpguard.Origins{policy.card.Origin()}, base)
	if restricted == base {
		t.Fatal("httpguard.Restrict returned caller-owned client")
	}
	if base.Transport != nil || base.CheckRedirect == nil {
		t.Fatal("httpguard.Restrict mutated caller-owned client")
	}
	req, err := http.NewRequest(http.MethodGet, "https://other.example/card", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if _, err := restricted.Do(req); !errors.Is(err, httpguard.ErrOriginNotAllowed) {
		t.Fatalf("Do error = %v, want httpguard.ErrOriginNotAllowed", err)
	}
	if redirectCalls.Load() != 0 {
		t.Fatalf("caller redirect policy invoked %d time(s) for blocked initial request", redirectCalls.Load())
	}
}

func testAgentCard(rpcURL string) *sdka2a.AgentCard {
	return &sdka2a.AgentCard{
		Name: "test",
		SupportedInterfaces: []*sdka2a.AgentInterface{
			sdka2a.NewAgentInterface(rpcURL, sdka2a.TransportProtocolJSONRPC),
		},
	}
}

func serveAgentCard(t *testing.T, card *sdka2a.AgentCard) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := jsonv2.MarshalWrite(w, card); err != nil {
			t.Errorf("encode Agent Card: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}
