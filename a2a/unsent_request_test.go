package a2a_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/a2a"
	"github.com/Tangerg/scope/core/tool"
)

type cardTransport struct {
	card string
	next http.RoundTripper
}

func (c cardTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method == http.MethodGet {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(c.card)), Request: request}, nil
	}
	return c.next.RoundTrip(request)
}

func TestRemoteCallStatesWhatBecameOfAnUnansweredRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	t.Cleanup(server.Close)
	refused := errors.New("connection refused")
	for _, protocol := range []string{"JSONRPC", "HTTP+JSON"} {
		for _, test := range []struct {
			name  string
			dial  func(ctx context.Context, end context.CancelFunc) (net.Conn, error)
			sent  bool
			cause error
		}{
			{name: "no connection", cause: refused, dial: func(context.Context, context.CancelFunc) (net.Conn, error) { return nil, refused }},
			{name: "no answer", sent: true, cause: io.EOF, dial: func(ctx context.Context, _ context.CancelFunc) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, "tcp", server.Listener.Addr().String())
			}},
			{name: "end of the call", sent: true, cause: context.Canceled, dial: func(ctx context.Context, end context.CancelFunc) (net.Conn, error) {
				end()
				<-ctx.Done()
				return nil, ctx.Err()
			}},
		} {
			t.Run(protocol+"/"+test.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				tools, err := a2a.OpenToolSet(t.Context(), a2a.Endpoint{CardURL: server.URL, HTTPClient: &http.Client{Transport: cardTransport{
					card: fmt.Sprintf(`{"name":"Remote","supportedInterfaces":[{"url":%q,"protocolBinding":%q,"protocolVersion":"1.0"}],"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"]}`, server.URL+"/rpc", protocol),
					next: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return test.dial(ctx, cancel) }},
				}}})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if closeErr := tools.Close(); closeErr != nil {
						t.Error(closeErr)
					}
				})
				binding, err := tool.Bind(tools.Tools()[0])
				if err != nil {
					t.Fatal(err)
				}
				invocation, err := binding.Contract().Prepare(tool.Request{Name: binding.Contract().Name(), Arguments: `{"message":"hello"}`}, tool.Admission{})
				if err != nil {
					t.Fatal(err)
				}
				_, err = binding.Call(ctx, invocation)
				failure, definite := tool.ClassifyFailure(err)
				if definite == test.sent || !definite && !errors.Is(err, test.cause) {
					t.Fatalf("definite=%t: %v", definite, err)
				}
				if !definite {
					return
				}
				if feedback, _ := failure.Output().Text(); feedback != "The remote agent request could not be sent." || !errors.Is(failure.Cause(), test.cause) {
					t.Fatalf("the model sees %q because of %v", feedback, failure.Cause())
				}
			})
		}
	}
}
