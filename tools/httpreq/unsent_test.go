package httpreq_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/tools/httpreq"
)

func TestToolStatesWhatBecameOfAnUnansweredRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	refused := errors.New("dial tcp 10.0.0.7:443: connection refused")
	dialing := func(dial func(ctx context.Context) error) *http.Client {
		return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return nil, dial(ctx) }}}
	}
	waiting := func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}
	for _, test := range []struct {
		name     string
		config   httpreq.ClientConfig
		kind     tool.FailureKind
		feedback string
		cause    error
	}{
		{name: "address outside the policy", kind: tool.FailureKindRejected, feedback: "httpreq: connection address is not allowed by client policy", cause: httpreq.ErrAddressNotAllowed},
		{name: "no connection", config: httpreq.ClientConfig{HTTPClient: dialing(func(context.Context) error { return refused })}, kind: tool.FailureKindFailed, feedback: "httpreq: no connection to host", cause: refused},
		{name: "no connection in time", config: httpreq.ClientConfig{HTTPClient: dialing(waiting), DefaultTimeout: time.Millisecond}, kind: tool.FailureKindFailed, feedback: "httpreq: no connection to host", cause: context.DeadlineExceeded},
		{name: "no answer", config: httpreq.ClientConfig{AllowedNetworks: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}, cause: io.EOF},
		{name: "end of the call", config: httpreq.ClientConfig{HTTPClient: dialing(func(ctx context.Context) error {
			cancel()
			return waiting(ctx)
		})}, cause: context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.config.AllowedHosts = []string{server.Listener.Addr().String()}
			client, err := httpreq.NewClient(test.config)
			if err != nil {
				t.Fatal(err)
			}
			executable, err := httpreq.NewTool(client)
			if err != nil {
				t.Fatal(err)
			}
			binding, err := tool.Bind(executable)
			if err != nil {
				t.Fatal(err)
			}
			invocation, err := binding.Contract().Prepare(tool.Request{Name: "http_request", Arguments: fmt.Sprintf(`{"url":%q}`, server.URL)}, tool.Admission{})
			if err != nil {
				t.Fatal(err)
			}
			_, err = binding.Call(ctx, invocation)
			cause := err
			failure, definite := tool.ClassifyFailure(err)
			if definite {
				cause = failure.Cause()
			}
			if feedback, _ := failure.Output().Text(); failure.Kind() != test.kind || feedback != test.feedback {
				t.Fatalf("the model reads %q of a call that %q: %v", feedback, failure.Kind(), err)
			}
			if errors.Is(cause, httpreq.ErrNotSent) != definite || !errors.Is(cause, test.cause) {
				t.Fatalf("definite=%t because of %v, want %v", definite, cause, test.cause)
			}
		})
	}
}
