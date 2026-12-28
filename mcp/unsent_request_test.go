package mcp_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/mcp"
)

type toolCallTransport struct{ call, other http.RoundTripper }

func (c toolCallTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.GetBody == nil {
		return c.other.RoundTrip(request)
	}
	body, err := request.GetBody()
	if err != nil {
		return nil, err
	}
	message, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	if bytes.Contains(message, []byte(`"tools/call"`)) {
		return c.call.RoundTrip(request)
	}
	return c.other.RoundTrip(request)
}

func TestRemoteCallStatesWhatBecameOfAnUnansweredRequest(t *testing.T) {
	refused := errors.New("connection refused")
	broken := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	t.Cleanup(broken.Close)
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "remote"}, nil)
	if err := registerTestTools(server, newConstantTool("probe")); err != nil {
		t.Fatal(err)
	}
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, nil)
	for _, test := range []struct {
		name  string
		dial  func(ctx context.Context, end context.CancelFunc) (net.Conn, error)
		sent  bool
		cause error
	}{
		{name: "no connection", cause: refused, dial: func(context.Context, context.CancelFunc) (net.Conn, error) { return nil, refused }},
		{name: "no answer", sent: true, cause: io.EOF, dial: func(ctx context.Context, _ context.CancelFunc) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "tcp", broken.Listener.Addr().String())
		}},
		{name: "end of the call", sent: true, cause: context.Canceled, dial: func(ctx context.Context, end context.CancelFunc) (net.Conn, error) {
			end()
			<-ctx.Done()
			return nil, ctx.Err()
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			endpoint := httptest.NewServer(handler)
			t.Cleanup(endpoint.Close)
			session, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "client"}, nil).Connect(t.Context(), &sdkmcp.StreamableClientTransport{
				Endpoint: endpoint.URL, DisableStandaloneSSE: true,
				HTTPClient: &http.Client{Transport: toolCallTransport{
					call:  &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return test.dial(ctx, cancel) }},
					other: endpoint.Client().Transport,
				}},
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = session.Close() })
			remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
			_, err = invokeTestTool(ctx, remote, `{}`)
			failure, definite := tool.ClassifyFailure(err)
			if definite == test.sent {
				t.Fatalf("call error = %v, want a definite failure: %t", err, !test.sent)
			}
			if test.sent {
				if !errors.Is(err, test.cause) {
					t.Fatalf("call error = %v, want %v", err, test.cause)
				}
				return
			}
			if !errors.Is(failure.Cause(), test.cause) {
				t.Fatalf("failure cause = %v, want %v", failure.Cause(), test.cause)
			}
			if text, textOnly := failure.Output().Text(); !textOnly || text != "The remote tool request could not be sent." {
				t.Fatalf("failure output = %q, want that the request was not sent", text)
			}
		})
	}
}
