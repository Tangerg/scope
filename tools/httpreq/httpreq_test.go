package httpreq

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

func TestToolUsesStrictTypedContract(t *testing.T) {
	client, err := NewClient(ClientConfig{AllowedHosts: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	tool, err := NewTool(client)
	if err != nil {
		t.Fatal(err)
	}
	definition := tool.Definition()
	if definition.Name != "http_request" {
		t.Fatalf("name = %q, want http_request", definition.Name)
	}
	var schema struct {
		AdditionalProperties bool `json:"additionalProperties"`
	}
	if decodeErr := jsonv2.Unmarshal(definition.InputSchema.JSON(), &schema); decodeErr != nil {
		t.Fatalf("decode schema: %v", decodeErr)
	}
	if schema.AdditionalProperties {
		t.Fatalf("schema permits unknown fields: %s", definition.InputSchema.JSON())
	}
	binding, err := toolcontract.Bind(tool)
	if err != nil {
		t.Fatal(err)
	}
	for _, arguments := range []string{
		`{"url":"https://example.com","timeout":5000}`,
		`{"url":"https://example.com","method":"get"}`,
		`{"url":"https://example.com","timeout_ms":120001}`,
		`{"url":"https://example.com","timeout_ms":1.0}`,
	} {
		if _, err := binding.Contract().Prepare(toolcontract.Request{Name: definition.Name, Arguments: arguments}, toolcontract.Admission{}); !errors.Is(err, toolcontract.ErrInvalidInvocation) {
			t.Errorf("Prepare(%s) = %v, want invalid invocation", arguments, err)
		}
	}
}

func TestNewClient_RequiresAllowlist(t *testing.T) {
	if _, err := NewClient(ClientConfig{}); !errors.Is(err, ErrMissingAllowedHosts) {
		t.Fatalf("want ErrMissingAllowedHosts, got %v", err)
	}
}

func TestClientConfigValidate(t *testing.T) {
	tests := []struct {
		name   string
		config ClientConfig
		want   error
	}{
		{name: "valid", config: ClientConfig{AllowedHosts: []string{"example.com"}}},
		{name: "missing hosts", config: ClientConfig{}, want: ErrMissingAllowedHosts},
		{name: "invalid host", config: ClientConfig{AllowedHosts: []string{"bad*host"}}, want: ErrInvalidClientConfig},
		{name: "host URL", config: ClientConfig{AllowedHosts: []string{"https://example.com"}}, want: ErrInvalidHostPattern},
		{name: "host with port", config: ClientConfig{AllowedHosts: []string{"example.com:8443", "*.example.com:8443", "[::1]:8080", "127.0.0.1:8080"}}},
		{name: "port zero", config: ClientConfig{AllowedHosts: []string{"example.com:0"}}, want: ErrInvalidHostPattern},
		{name: "port out of range", config: ClientConfig{AllowedHosts: []string{"example.com:65536"}}, want: ErrInvalidHostPattern},
		{name: "empty port", config: ClientConfig{AllowedHosts: []string{"example.com:"}}, want: ErrInvalidHostPattern},
		{name: "named port", config: ClientConfig{AllowedHosts: []string{"example.com:https"}}, want: ErrInvalidHostPattern},
		{name: "invalid network", config: ClientConfig{AllowedHosts: []string{"example.com"}, AllowedNetworks: []netip.Prefix{{}}}, want: ErrInvalidClientConfig},
		{name: "networks with a supplied transport", config: ClientConfig{AllowedHosts: []string{"example.com"}, AllowedNetworks: loopback, HTTPClient: &http.Client{Transport: &http.Transport{}}}, want: ErrInvalidClientConfig},
		{name: "networks with a client using the own transport", config: ClientConfig{AllowedHosts: []string{"example.com"}, AllowedNetworks: loopback, HTTPClient: &http.Client{}}},
		{name: "wildcard IP", config: ClientConfig{AllowedHosts: []string{"*.127.0.0.1"}}, want: ErrInvalidHostPattern},
		{name: "blank method", config: ClientConfig{AllowedHosts: []string{"example.com"}, AllowedMethods: []Method{""}}, want: ErrInvalidClientConfig},
		{name: "unsupported method", config: ClientConfig{AllowedHosts: []string{"example.com"}, AllowedMethods: []Method{"CONNECT"}}, want: ErrInvalidMethod},
		{name: "negative timeout", config: ClientConfig{AllowedHosts: []string{"example.com"}, DefaultTimeout: -time.Second}, want: ErrInvalidClientConfig},
		{name: "excessive timeout", config: ClientConfig{AllowedHosts: []string{"example.com"}, DefaultTimeout: MaxRequestTimeout + time.Nanosecond}, want: ErrInvalidClientConfig},
		{name: "negative response limit", config: ClientConfig{AllowedHosts: []string{"example.com"}, MaxResponseBytes: -1}, want: ErrInvalidClientConfig},
		{name: "response limit overflow", config: ClientConfig{AllowedHosts: []string{"example.com"}, MaxResponseBytes: maxSupportedResponseBytes + 1}, want: ErrInvalidClientConfig},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.config.Validate()
			if test.want == nil && err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
			if test.want != nil && !errors.Is(err, test.want) {
				t.Fatalf("Validate() error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestRedirectPolicyRejectsNonHTTPURL(t *testing.T) {
	policy, err := (ClientConfig{AllowedHosts: []string{"example.com"}}).compilePolicy()
	if err != nil {
		t.Fatal(err)
	}
	request := &http.Request{Method: http.MethodGet, URL: &url.URL{Scheme: "ftp", Host: "example.com"}}
	if err := policy.checkRedirect(request, nil); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("checkRedirect error = %v, want ErrInvalidURL", err)
	}
}

func TestMethod(t *testing.T) {
	if got, err := Method("").Normalize(); err != nil || got != MethodGET {
		t.Fatalf("empty Method.Normalize() = %q, %v; want %q", got, err, MethodGET)
	}
	if got, err := Method(" post ").Normalize(); err != nil || got != MethodPOST {
		t.Fatalf("Method(post).Normalize() = %q, %v; want %q", got, err, MethodPOST)
	}
	if got, err := Method("CONNECT").Normalize(); got != "" || !errors.Is(err, ErrInvalidMethod) {
		t.Fatalf("Method(CONNECT).Normalize() = %q, %v", got, err)
	}
	if err := Method("CONNECT").Validate(); !errors.Is(err, ErrInvalidMethod) {
		t.Fatalf("Method(CONNECT).Validate() error = %v, want ErrInvalidMethod", err)
	}
}

func TestAllowlistNormalizesDNSAndIPHosts(t *testing.T) {
	allowlist, err := NewAllowlist([]string{"BÜCHER.example.", "[2001:db8::1]"})
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"bücher.example", "xn--bcher-kva.example.", "[2001:db8::1]"} {
		if !allowlist.Allows(httpsURL(host)) {
			t.Errorf("normalized host %q should be allowed", host)
		}
	}
}

func TestDoSendsTheNormalizedRequestAndLeavesItsInputAlone(t *testing.T) {
	var method, target string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		method, target = r.Method, r.URL.String()
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientConfig{
		AllowedHosts: []string{strings.TrimPrefix(srv.URL, "http://")}, AllowedNetworks: loopback,
		AllowedMethods: []Method{MethodPOST},
	})
	if err != nil {
		t.Fatal(err)
	}
	rawURL := "  " + srv.URL + "/path?z=1&a=2  "
	request := &Request{URL: rawURL, Method: " post ", Query: map[string]string{"q": "scope"}}
	if _, err := client.Do(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || target != "/path?a=2&q=scope&z=1" {
		t.Fatalf("sent %s %s", method, target)
	}
	if request.URL != rawURL || request.Method != " post " || len(request.Query) != 1 {
		t.Fatalf("Do changed its input: %#v", request)
	}
}

func TestDo_HostAllowlist(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("X-Multi", "first")
		w.Header().Add("X-Multi", "second")
		w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)

	srvURL := srv.URL
	authority := srv.Listener.Addr().String()

	client, err := NewClient(ClientConfig{AllowedHosts: []string{authority}, AllowedNetworks: loopback})
	if err != nil {
		t.Fatal(err)
	}

	resp, err := client.Do(t.Context(), &Request{URL: srvURL + "/x"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 200 || string(resp.Body.Bytes()) != "ok" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if values := resp.Headers["X-Multi"]; len(values) != 2 || string(values[0].Bytes()) != "first" || string(values[1].Bytes()) != "second" {
		t.Fatalf("multi-value response header = %v", values)
	}

	if _, err := client.Do(t.Context(), &Request{URL: "https://blocked.example.com/x"}); !errors.Is(err, ErrHostNotAllowed) || !errors.Is(err, ErrNotSent) {
		t.Fatalf("want an unsent ErrHostNotAllowed, got %v", err)
	}
}

func TestNilClientRejectsRequest(t *testing.T) {
	var client *Client
	if _, err := client.Do(t.Context(), &Request{URL: "https://example.com"}); !errors.Is(err, ErrNilClient) {
		t.Fatalf("nil Client.Do error = %v, want ErrNilClient", err)
	}
}

func TestDo_RedirectHostAllowlist(t *testing.T) {
	t.Run("allows redirect to permitted host", func(t *testing.T) {
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "redirected")
		}))
		t.Cleanup(target.Close)
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		}))
		t.Cleanup(source.Close)

		client, err := NewClient(ClientConfig{AllowedHosts: []string{testURLHost(t, source.URL), testURLHost(t, target.URL)}, AllowedNetworks: loopback})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(t.Context(), &Request{URL: source.URL})
		if err != nil {
			t.Fatalf("follow permitted redirect: %v", err)
		}
		if string(resp.Body.Bytes()) != "redirected" {
			t.Fatalf("body = %q, want redirected", resp.Body.Bytes())
		}
	})

	t.Run("rejects redirect to blocked host", func(t *testing.T) {
		var targetHit atomic.Bool
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHit.Store(true)
			_, _ = io.WriteString(w, "secret")
		}))
		t.Cleanup(target.Close)
		blockedTarget := testURLWithHostname(t, target.URL, "localhost")
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, blockedTarget, http.StatusFound)
		}))
		t.Cleanup(source.Close)

		callerPolicyErr := errors.New("caller redirect policy")
		httpClient := &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return callerPolicyErr
			},
		}
		client, err := NewClient(ClientConfig{
			AllowedHosts:    []string{testURLHost(t, source.URL)},
			AllowedNetworks: loopback,
			HTTPClient:      httpClient,
		})
		if err != nil {
			t.Fatal(err)
		}
		if checkRedirectErr := httpClient.CheckRedirect(nil, nil); !errors.Is(checkRedirectErr, callerPolicyErr) {
			t.Fatalf("NewClient mutated caller-owned redirect policy: %v", checkRedirectErr)
		}
		_, err = client.Do(t.Context(), &Request{URL: source.URL})
		if !errors.Is(err, ErrHostNotAllowed) || errors.Is(err, ErrNotSent) {
			t.Fatalf("redirect error = %v, want ErrHostNotAllowed after the first request was sent", err)
		}
		if targetHit.Load() {
			t.Fatal("blocked redirect reached its target")
		}
	})
}

func TestDo_RedirectRevalidatesMethod(t *testing.T) {
	var targetHits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/found":
			http.Redirect(w, r, "/target", http.StatusFound)
		case "/temporary":
			http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
		case "/target":
			targetHits.Add(1)
			_, _ = io.WriteString(w, r.Method)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	client, err := NewClient(ClientConfig{
		AllowedHosts:    []string{testURLHost(t, srv.URL)},
		AllowedNetworks: loopback,
		AllowedMethods:  []Method{MethodPOST},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, redirectErr := client.Do(t.Context(), &Request{URL: srv.URL + "/found", Method: MethodPOST}); !errors.Is(redirectErr, ErrMethodNotAllowed) {
		t.Fatalf("302 redirect error = %v, want ErrMethodNotAllowed", redirectErr)
	}
	if targetHits.Load() != 0 {
		t.Fatal("redirect with rewritten, disallowed method reached its target")
	}

	response, err := client.Do(t.Context(), &Request{URL: srv.URL + "/temporary", Method: MethodPOST})
	if err != nil {
		t.Fatalf("307 redirect: %v", err)
	}
	if string(response.Body.Bytes()) != string(MethodPOST) || targetHits.Load() != 1 {
		t.Fatalf("307 response = %#v, target hits = %d", response, targetHits.Load())
	}
}

func TestDo_WildcardHost(t *testing.T) {
	client, err := NewClient(ClientConfig{AllowedHosts: []string{"*.example.com"}})
	if err != nil {
		t.Fatal(err)
	}

	if !client.policy.allowedHosts.Allows(httpsURL("api.example.com")) {
		t.Error("api.example.com should match *.example.com")
	}
	if !client.policy.allowedHosts.Allows(httpsURL("a.b.example.com")) {
		t.Error("a.b.example.com should match *.example.com")
	}
	if client.policy.allowedHosts.Allows(httpsURL("example.com")) {
		t.Error("example.com should NOT match *.example.com (suffix-only)")
	}
	if client.policy.allowedHosts.Allows(httpsURL("evilexample.com")) {
		t.Error("evilexample.com should NOT match *.example.com")
	}
}

func TestDo_MethodAllowlist(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(r.Method))
	}))
	t.Cleanup(srv.Close)

	authority := srv.Listener.Addr().String()

	client, err := NewClient(ClientConfig{AllowedHosts: []string{authority}, AllowedNetworks: loopback})
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.Do(t.Context(), &Request{URL: srv.URL, Method: "POST"})
	if !errors.Is(err, ErrMethodNotAllowed) {
		t.Fatalf("default methods should block POST, got %v", err)
	}

	writeClient, err := NewClient(ClientConfig{
		AllowedHosts:    []string{authority},
		AllowedNetworks: loopback,
		AllowedMethods:  []Method{MethodGET, MethodPOST},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := writeClient.Do(t.Context(), &Request{URL: srv.URL, Method: "post"})
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Body.Bytes()) != "POST" {
		t.Fatalf("server saw method %q, want POST", resp.Body.Bytes())
	}
}

func TestDo_ValidatesMethodAndTimeout(t *testing.T) {
	client, err := NewClient(ClientConfig{AllowedHosts: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		request Request
		want    error
	}{
		{name: "method", request: Request{URL: "https://example.com", Method: "CONNECT"}, want: ErrInvalidMethod},
		{name: "negative timeout", request: Request{URL: "https://example.com", TimeoutMS: -1}, want: ErrInvalidRequestTimeout},
		{name: "large timeout", request: Request{URL: "https://example.com", TimeoutMS: int(MaxRequestTimeout/time.Millisecond) + 1}, want: ErrInvalidRequestTimeout},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := client.Do(t.Context(), &test.request); !errors.Is(err, test.want) {
				t.Fatalf("Do() error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestDo_ResponseTruncation(t *testing.T) {
	payload := strings.Repeat("x", 1000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, payload)
	}))
	t.Cleanup(srv.Close)

	authority := srv.Listener.Addr().String()

	client, err := NewClient(ClientConfig{
		AllowedHosts:     []string{authority},
		AllowedNetworks:  loopback,
		MaxResponseBytes: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	resp, err := client.Do(t.Context(), &Request{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Truncated {
		t.Error("expected Truncated=true")
	}
	if len(resp.Body.Bytes()) != 100 {
		t.Errorf("body length = %d, want 100", len(resp.Body.Bytes()))
	}
}

func TestDo_InvalidURL(t *testing.T) {
	client, err := NewClient(ClientConfig{AllowedHosts: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "ftp://example.com", "not-a-url", "/relative"} {
		if _, err := client.Do(t.Context(), &Request{URL: bad}); err == nil {
			t.Errorf("URL %q should be rejected", bad)
		}
	}
}

func TestDo_DefaultHeadersAndQuery(t *testing.T) {
	var sawAuth, sawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawQuery = r.URL.Query().Get("q")
		w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)

	authority := srv.Listener.Addr().String()
	client, err := NewClient(ClientConfig{
		AllowedHosts:    []string{authority},
		AllowedNetworks: loopback,
		DefaultHeaders:  map[string]string{"Authorization": "Bearer secret"},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.Do(t.Context(), &Request{
		URL:   srv.URL,
		Query: map[string]string{"q": "hello"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sawAuth != "Bearer secret" {
		t.Errorf("DefaultHeaders not applied; got %q", sawAuth)
	}
	if sawQuery != "hello" {
		t.Errorf("Query not applied; got %q", sawQuery)
	}
}

// loopback admits the test servers, which listen on the IPv4 loopback address.
var loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}

func testURLHost(t *testing.T, rawURL string) string {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse test URL: %v", err)
	}
	return parsed.Host
}

func httpsURL(host string) *url.URL { return &url.URL{Scheme: "https", Host: host} }

func testURLWithHostname(t *testing.T, rawURL, hostname string) string {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse test URL: %v", err)
	}
	parsed.Host = net.JoinHostPort(hostname, parsed.Port())
	return parsed.String()
}

func TestRequestTimeoutBoundsASentCall(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	client, err := NewClient(ClientConfig{AllowedHosts: []string{srv.Listener.Addr().String()}, AllowedNetworks: loopback})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Do(t.Context(), &Request{URL: srv.URL + "/slow", TimeoutMS: 20})
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrNotSent) {
		t.Fatalf("want a sent call that timed out, got %v", err)
	}
	if _, err := client.Do(t.Context(), nil); !errors.Is(err, ErrNilRequest) || !errors.Is(err, ErrNotSent) {
		t.Fatalf("want an unsent ErrNilRequest, got %v", err)
	}
}
