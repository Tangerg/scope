package httpguard_test

import (
	"testing"

	"github.com/Tangerg/scope/httpguard"
)

// A credential bound to an endpoint must not split across spellings of one
// authority, while an escaped separator stays distinct because a proxy may
// route it differently from the separator it encodes.
func TestEndpointCanonicalBaseIdentifiesOneAuthorityAndPath(t *testing.T) {
	const canonical = "https://xn--bcher-kva.example:443/v1"
	for _, raw := range []string{"https://BÜCHER.example/v1/", "https://xn--bcher-kva.example:443/v1", "https://bücher.example:0443/v1"} {
		endpoint, err := httpguard.ParseEndpoint(raw)
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if got := endpoint.CanonicalBase(); got != canonical {
			t.Fatalf("%q canonical base = %q, want %q", raw, got, canonical)
		}
	}
	escaped, err := httpguard.ParseEndpoint("https://api.example/a%2Fb")
	if err != nil {
		t.Fatal(err)
	}
	separated, err := httpguard.ParseEndpoint("https://api.example/a/b")
	if err != nil {
		t.Fatal(err)
	}
	if escaped.CanonicalBase() == separated.CanonicalBase() || escaped.String() != "https://api.example/a%2Fb" {
		t.Fatalf("escaped base = %q (%q), separated base = %q", escaped.CanonicalBase(), escaped, separated.CanonicalBase())
	}
}

func TestEndpointRejectsUnusableAuthorities(t *testing.T) {
	for _, raw := range []string{
		"https://api.example:0/",
		"https://api.example:65536/",
		"https://bad host.example/",
	} {
		if _, err := httpguard.ParseEndpoint(raw); err == nil {
			t.Fatalf("%q was admitted", raw)
		}
	}
}

// Plain HTTP may carry a credential only to this machine, and a listener that
// must stay on it needs a literal address rather than a name that resolves.
func TestEndpointLoopbackNamesOnlyThisMachine(t *testing.T) {
	for _, sample := range []struct {
		raw          string
		loopback, ip bool
	}{
		{raw: "http://LOCALHOST:8080/", loopback: true},
		{raw: "http://127.0.0.2/", loopback: true, ip: true},
		{raw: "http://[::1]:9/", loopback: true, ip: true},
		{raw: "http://[::1%25lo0]/"},
		{raw: "http://localhost.example/"},
		{raw: "http://10.0.0.1/"},
	} {
		endpoint, err := httpguard.ParseEndpoint(sample.raw)
		if err != nil {
			t.Fatalf("%q: %v", sample.raw, err)
		}
		if endpoint.Loopback() != sample.loopback || endpoint.LoopbackIP() != sample.ip {
			t.Fatalf("%q loopback = %t, IP = %t", sample.raw, endpoint.Loopback(), endpoint.LoopbackIP())
		}
	}
}
