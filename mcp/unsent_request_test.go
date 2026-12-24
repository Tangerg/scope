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
	"github.com/stretchr/testify/require"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	scopemcp "github.com/Tangerg/scope/mcp"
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
	require.NoError(t, registerTestTools(server, newConstantTool("probe")))
	serve := func(*http.Request) *sdkmcp.Server { return server }
	for _, protocol := range []struct {
		name      string
		handler   http.Handler
		transport func(endpoint string, client *http.Client) sdkmcp.Transport
	}{
		{name: "streamable", handler: sdkmcp.NewStreamableHTTPHandler(serve, nil), transport: func(endpoint string, client *http.Client) sdkmcp.Transport {
			return &sdkmcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: client, DisableStandaloneSSE: true}
		}},
		{name: "sse", handler: sdkmcp.NewSSEHandler(serve, nil), transport: func(endpoint string, client *http.Client) sdkmcp.Transport {
			return &sdkmcp.SSEClientTransport{Endpoint: endpoint, HTTPClient: client}
		}},
	} {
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
			t.Run(protocol.name+"/"+test.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				remote := httptest.NewServer(protocol.handler)
				t.Cleanup(remote.Close)
				session, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "client"}, nil).Connect(t.Context(), protocol.transport(remote.URL, &http.Client{Transport: toolCallTransport{
					call:  &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return test.dial(ctx, cancel) }},
					other: remote.Client().Transport,
				}}), nil)
				require.NoError(t, err)
				t.Cleanup(func() { _ = session.Close() })
				tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
				require.NoError(t, err)
				require.Len(t, tools, 1)
				_, err = invokeTestTool(ctx, tools[0], `{}`)
				failure, definite := tool.ClassifyFailure(err)
				require.Equal(t, !test.sent, definite, "call error = %v", err)
				if !definite {
					require.ErrorIs(t, err, test.cause)
					return
				}
				text, textOnly := failure.Output().Text()
				require.True(t, textOnly)
				require.Equal(t, "The remote tool request could not be sent.", text)
				require.ErrorIs(t, failure.Cause(), test.cause)
			})
		}
	}
}
