package httpguard_test

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Tangerg/scope/httpguard"
)

func TestOriginEqualityUsesEffectivePortAndIgnoresResource(t *testing.T) {
	for _, test := range []struct {
		left, right string
		equal       bool
	}{
		{left: "https://API.example/resource?q=one", right: "https://api.example:443/other#fragment", equal: true},
		{left: "http://API.example", right: "http://api.example:80", equal: true},
		{left: "https://[::1]", right: "https://[::1]:443", equal: true},
		{left: "https://api.example", right: "https://api.example:8443"},
		{left: "https://api.example", right: "http://api.example:443"},
		{left: "https://api.example", right: "https://child.api.example"},
	} {
		t.Run(test.left+"/"+test.right, func(t *testing.T) {
			leftURL, err := url.Parse(test.left)
			if err != nil {
				t.Fatal(err)
			}
			rightURL, err := url.Parse(test.right)
			if err != nil {
				t.Fatal(err)
			}
			left, err := httpguard.NewOrigin(leftURL)
			if err != nil {
				t.Fatal(err)
			}
			right, err := httpguard.NewOrigin(rightURL)
			if err != nil {
				t.Fatal(err)
			}
			if (left == right) != test.equal {
				t.Fatalf("origin equality = %t, want %t", left == right, test.equal)
			}
		})
	}
}

func TestOriginRejectsMissingAndConflictingAuthorities(t *testing.T) {
	endpoint, err := url.Parse("https://api.example")
	if err != nil {
		t.Fatal(err)
	}
	origin, err := httpguard.NewOrigin(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	endpoint.Host = "changed.example"
	for _, request := range []*http.Request{
		nil,
		{},
		{URL: &url.URL{Scheme: "https", Host: "other.example"}},
		{URL: &url.URL{Scheme: "https", Host: "api.example"}, Host: "other.example"},
		{URL: &url.URL{Scheme: "https", Host: "api.example"}, Host: "api.example:8443"},
	} {
		if validateErr := origin.ValidateRequest(request); !errors.Is(validateErr, httpguard.ErrOriginNotAllowed) {
			t.Fatalf("unauthorized request: %v", validateErr)
		}
	}
	request := &http.Request{URL: &url.URL{Scheme: "https", Host: "API.example:443"}, Host: "api.example"}
	if err = origin.ValidateRequest(request); err != nil {
		t.Fatalf("immutable origin lost equivalent authority: %v", err)
	}
	if err = (httpguard.Origin{}).ValidateRequest(request); !errors.Is(err, httpguard.ErrOriginNotAllowed) {
		t.Fatalf("zero origin authorized a request: %v", err)
	}
	if _, err = httpguard.NewOrigin(nil); err == nil {
		t.Fatal("nil endpoint constructed an origin")
	}
}

func TestOriginRejectsOpaqueEndpoints(t *testing.T) {
	endpoint := &url.URL{Scheme: "http", Host: "api.example", Opaque: "//other.example/private"}
	if _, err := httpguard.NewOrigin(endpoint); err == nil {
		t.Fatal("opaque endpoint constructed an origin from an authority it can replace")
	}
}

func TestParseBaseURLAdmitsAnEndpointAndItsBasePath(t *testing.T) {
	for raw, valid := range map[string]bool{
		"https://api.example":          true,
		"https://api.example/v1/":      true,
		"http://127.0.0.1:8080/api":    true,
		"https://api.example/v1?key=1": false,
		"https://api.example/v1?":      false,
		"https://api.example/v1#top":   false,
		"https://api.example/v1#":      false,
		"https://user@api.example/v1":  false,
		"ftp://api.example/v1":         false,
		"https:///missing-host":        false,
		"/relative":                    false,
	} {
		if _, err := httpguard.ParseBaseURL(raw); (err == nil) != valid {
			t.Errorf("ParseBaseURL(%q) error = %v, want valid %t", raw, err, valid)
		}
	}
}

func TestNamespaceHoldsItsOriginsAndDomain(t *testing.T) {
	origins, err := httpguard.ParseOrigins([]string{"http://localhost:9123", "https://files.example"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range []struct {
		raw     string
		allowed bool
	}{
		{"http://localhost:9123/file", true},
		{"https://FILES.example:443/file", true},
		{"https://provider.test/file", true},
		{"https://eu1.provider.test/file", true},
		{"https://A.B.provider.test/file", true},
		{"http://localhost:9124/file", false},
		{"http://eu1.provider.test/file", false},
		{"https://eu1.provider.test:8443/file", false},
		{"https://evilprovider.test/file", false},
		{"https://provider.test.evil/file", false},
		{"https://provider.test./file", false},
		{"https://user@eu1.provider.test/file", false},
	} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, sample.raw, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		namespace := httpguard.Namespace{Origins: origins, Domain: "provider.test"}
		if err := namespace.ValidateRequest(request); (err == nil) != sample.allowed || err != nil && !errors.Is(err, httpguard.ErrOriginNotAllowed) {
			t.Errorf("%s: %v, want allowed %t", sample.raw, err, sample.allowed)
		}
		if sample.allowed {
			request.Host = "eu2.provider.test"
			if err := namespace.ValidateRequest(request); !errors.Is(err, httpguard.ErrOriginNotAllowed) {
				t.Errorf("%s: a different authority on the wire returned %v", sample.raw, err)
			}
		}
	}
	for _, raw := range []string{"https://provider.test", "https://any.host."} {
		origin, err := httpguard.ParseOrigin(raw)
		if err != nil {
			t.Fatal(err)
		}
		if (httpguard.Namespace{}).Contains(origin) || (httpguard.Namespace{}).Contains(httpguard.Origin{}) {
			t.Errorf("an empty namespace holds %s", origin)
		}
	}
	if _, err := httpguard.ParseOrigins([]string{"https://files.example", "https://files.example/path"}); err == nil || !strings.Contains(err.Error(), "origin 1") {
		t.Fatalf("a resource among origins returned %v", err)
	}
}

func TestParseOriginAdmitsOnlyAnAuthority(t *testing.T) {
	for raw, valid := range map[string]bool{
		"https://api.example":      true,
		"https://api.example/":     true,
		"http://api.example:8080":  true,
		"https://api.example/v1":   false,
		"https://api.example/?q=1": false,
		"https://api.example/?":    false,
		"https://api.example/#top": false,
		"https://api.example#":     false,
		"ftp://api.example":        false,
		"https://user@api.example": false,
		"/relative":                false,
	} {
		if _, err := httpguard.ParseOrigin(raw); (err == nil) != valid {
			t.Errorf("ParseOrigin(%q) error = %v, want valid %t", raw, err, valid)
		}
	}
}

func TestRestrictedClientReachesOnlyItsOrigins(t *testing.T) {
	first, err := httpguard.ParseOrigin("https://first.example")
	if err != nil {
		t.Fatal(err)
	}
	second, err := httpguard.ParseOrigin("https://second.example")
	if err != nil {
		t.Fatal(err)
	}
	third, err := httpguard.ParseOrigin("https://third.example")
	if err != nil {
		t.Fatal(err)
	}
	if _, restrictErr := httpguard.Restrict(nil, nil); restrictErr == nil {
		t.Fatal("a client was restricted to no origin")
	}
	if _, restrictErr := httpguard.Restrict(nil, httpguard.Origins{first, {}}); restrictErr == nil {
		t.Fatal("a client was restricted to the zero origin")
	}
	calls := 0
	host := &http.Client{Transport: &recordingTransport{roundTrip: func(request *http.Request) (*http.Response, error) {
		calls++
		return reply(request, http.StatusOK, ""), nil
	}}}
	allowed := httpguard.Origins{first, second}
	restricted, err := httpguard.Restrict(host, allowed)
	if err != nil {
		t.Fatal(err)
	}
	allowed[0] = third
	for _, test := range []struct {
		target     string
		authority  string
		authorized bool
	}{
		{target: "https://first.example/a", authorized: true},
		{target: "https://second.example/b", authorized: true},
		{target: "https://third.example/c"},
		{target: "https://first.example/a", authority: "second.example"},
		{target: "https://first.example/a", authority: "FIRST.example:443", authorized: true},
	} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, test.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		if test.authority != "" {
			request.Host = test.authority
		}
		response, err := restricted.Do(request)
		if test.authorized != (err == nil) || err != nil && !errors.Is(err, httpguard.ErrOriginNotAllowed) {
			t.Fatalf("Do(%s, %s) error = %v, want allowed %t", test.target, test.authority, err, test.authorized)
		}
		if response != nil {
			_ = response.Body.Close()
		}
	}
	if calls != 3 || restricted == host || host.CheckRedirect != nil {
		t.Fatalf("calls = %d; restriction must reach only authorized origins without changing the host", calls)
	}
}
