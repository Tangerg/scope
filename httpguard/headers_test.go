package httpguard_test

import (
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/Tangerg/scope/httpguard"
)

func TestCallerHeadersAreCanonicalAndIndependent(t *testing.T) {
	features := []string{"one", "two"}
	headers, err := httpguard.CallerHeaders(http.Header{"x-feature": features, "User-Agent": nil}, "X-Version")
	if err != nil {
		t.Fatal(err)
	}
	features[0] = "changed"
	if names := slices.Sorted(maps.Keys(headers)); !slices.Equal(names, []string{"User-Agent", "X-Feature"}) {
		t.Fatalf("admitted names = %q", names)
	}
	if values := headers.Values("X-Feature"); !slices.Equal(values, []string{"one", "two"}) {
		t.Fatalf("admitted values = %q", values)
	}
}

func TestCallerHeadersCannotReplaceWhatTheAdapterOwns(t *testing.T) {
	for name, headers := range map[string]http.Header{
		"authorization":       {"authorization": {"other"}},
		"proxy authorization": {"Proxy-Authorization": {"other"}},
		"cookie":              {"COOKIE": {"other"}},
		"api key":             {"api-key": {"other"}},
		"x api key":           {"X-API-Key": {"other"}},
		"removed credential":  {"Authorization": nil},
		"adapter header":      {"x-version": {"other"}},
		"two spellings":       {"X-App": {"one"}, "x-app": {"two"}},
	} {
		t.Run(name, func(t *testing.T) {
			if admitted, err := httpguard.CallerHeaders(headers, "X-Version"); err == nil {
				t.Fatalf("CallerHeaders(%v) = %v", headers, admitted)
			}
		})
	}
}
