package httpguard_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/httpguard"
)

type silentTransport struct{}

func (silentTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no answer")
}

func TestSendTraceDeniesOnlyWhatFoundNoConnection(t *testing.T) {
	refuse := func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("connection refused") }
	abort := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	serve := func(t *testing.T, handler http.Handler, http2 bool) *httptest.Server {
		server := httptest.NewUnstartedServer(handler)
		server.EnableHTTP2 = http2
		if http2 {
			server.StartTLS()
		} else {
			server.Start()
		}
		t.Cleanup(server.Close)
		return server
	}
	for _, test := range []struct {
		name string
		open func(t *testing.T) (*http.Client, string)
		want bool
	}{
		{name: "no connection", open: func(*testing.T) (*http.Client, string) {
			return &http.Client{Transport: &http.Transport{DialContext: refuse}}, "http://api.example"
		}},
		{name: "failed TLS handshake", open: func(t *testing.T) (*http.Client, string) {
			server := serve(t, abort, false)
			return server.Client(), strings.Replace(server.URL, "http://", "https://", 1)
		}},
		{name: "no answer", want: true, open: func(t *testing.T) (*http.Client, string) {
			server := serve(t, abort, false)
			return server.Client(), server.URL
		}},
		{name: "no answer over HTTP/2", want: true, open: func(t *testing.T) (*http.Client, string) {
			server := serve(t, http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
				if request.ProtoMajor != 2 {
					t.Errorf("request over %s", request.Proto)
				}
				panic(http.ErrAbortHandler)
			}), true)
			return server.Client(), server.URL
		}},
		// The transport sends a request with an idempotency key again when a
		// reused connection breaks, and reports only the last failure.
		{name: "no connection to send a request again", want: true, open: func(t *testing.T) (*http.Client, string) {
			var requests, dials atomic.Int32
			server := serve(t, http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				if requests.Add(1) > 1 {
					panic(http.ErrAbortHandler)
				}
				writer.WriteHeader(http.StatusNoContent)
			}), false)
			client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				if dials.Add(1) > 1 {
					return refuse(ctx, network, address)
				}
				return new(net.Dialer).DialContext(ctx, network, address)
			}}}
			t.Cleanup(client.CloseIdleConnections)
			if err := send(t.Context(), t, client, server.URL); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if requests.Load() != 2 || dials.Load() != 2 {
					t.Errorf("%d requests over %d connections, want the second request on a reused one", requests.Load(), dials.Load())
				}
			})
			return client, server.URL
		}},
		{name: "transport without reports", want: true, open: func(*testing.T) (*http.Client, string) {
			return &http.Client{Transport: silentTransport{}}, "http://api.example"
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, address := test.open(t)
			ctx, sent := httpguard.WithSendTrace(t.Context())
			err := send(ctx, t, client, address)
			if err == nil || sent() != test.want {
				t.Fatalf("sent() = %t after %v, want %t", sent(), err, test.want)
			}
		})
	}
}

func send(ctx context.Context, t *testing.T, client *http.Client, address string) error {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader("prompt"))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Idempotency-Key", "call")
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	return response.Body.Close()
}
