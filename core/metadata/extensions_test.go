package metadata_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/metadata"
)

func TestExtensionsOwnNamespaceAndValues(t *testing.T) {
	var extensions metadata.Extensions
	if err := extensions.Set("provider/options", map[string]any{"enabled": true}); err != nil {
		t.Fatal(err)
	}
	decoded, found, err := extensions.Decode[map[string]bool]("provider/options")
	if err != nil || !found || !decoded["enabled"] {
		t.Fatalf("Decode() = %#v, %v, %v", decoded, found, err)
	}
	if setErr := extensions.Set("invalid", true); setErr == nil {
		t.Fatal("Set accepted an unnamespaced key")
	}

	clone := extensions.Clone()
	if setErr := clone.Set("provider/options", false); setErr != nil {
		t.Fatal(setErr)
	}
	original, _, err := extensions.Decode[map[string]bool]("provider/options")
	if err != nil || !original["enabled"] {
		t.Fatal("Clone aliased the original")
	}
}

func TestExtensionsDecodeAdmitsOnlyDeclaredMembers(t *testing.T) {
	type nested struct {
		Known string `json:"known"`
	}
	type options struct {
		Nested *nested `json:"nested,omitzero"`
	}
	for encoded, unknown := range map[string]bool{
		`{"nested":{"known":"value"}}`:   false,
		`{"other":1}`:                    true,
		`{"nested":{"other":null}}`:      true,
		`{"nested":{"known":"v"},"x":0}`: true,
	} {
		var extensions metadata.Extensions
		if err := extensions.Set("provider/request", json.RawMessage(encoded)); err != nil {
			t.Fatal(err)
		}
		_, found, err := extensions.Decode[options]("provider/request")
		if !found || errors.Is(err, jsonv2.ErrUnknownName) != unknown || (err != nil) != unknown {
			t.Errorf("Decode(%s) = found %t, error %v; want unknown member %t", encoded, found, err, unknown)
		}
		if open, found, err := extensions.Decode[map[string]any]("provider/request"); err != nil || !found || len(open) == 0 {
			t.Errorf("Decode(%s) into an open map = %v, %t, %v", encoded, open, found, err)
		}
	}
}

func TestExtensionsDecodeDistinguishesNullFromAbsent(t *testing.T) {
	var extensions metadata.Extensions
	if _, found, err := extensions.Decode[*struct{}]("provider/request"); found || err != nil {
		t.Fatalf("absent extension = found %t, error %v", found, err)
	}
	if err := extensions.Set("provider/request", nil); err != nil {
		t.Fatal(err)
	}
	if _, found, err := extensions.Decode[*struct{}]("provider/request"); !found || err == nil {
		t.Fatalf("null extension = found %t, error %v", found, err)
	}
}

func TestExtensionsJSONRejectsInvalidKeys(t *testing.T) {
	var extensions metadata.Extensions
	if err := jsonv2.Unmarshal([]byte(`{"invalid":true}`), &extensions); err == nil {
		t.Fatal("UnmarshalJSON accepted an unnamespaced key")
	}
	if err := (*metadata.Extensions)(nil).Set("provider/value", true); !errors.Is(err, metadata.ErrNilMap) {
		t.Fatalf("nil Set error = %v", err)
	}
	if _, _, err := extensions.Decode[bool]("invalid"); err == nil {
		t.Fatal("Decode accepted an unnamespaced key")
	}
	if err := jsonv2.Unmarshal([]byte(`{"provider/value":`), &extensions); err == nil {
		t.Fatal("UnmarshalJSON accepted invalid JSON")
	}
}

func TestExtensionsMergeEqualityAndJSON(t *testing.T) {
	var first, second metadata.Extensions
	if !first.IsZero() {
		t.Fatal("zero Extensions is not zero")
	}
	if err := first.Set("provider/first", 1); err != nil {
		t.Fatal(err)
	}
	if err := second.Set("provider/second", []string{"two"}); err != nil {
		t.Fatal(err)
	}
	first.Merge(second)
	if value, ok, err := first.Decode[[]string]("provider/second"); err != nil || !ok || len(value) != 1 || value[0] != "two" {
		t.Fatalf("merged extension = %v, %t, %v", value, ok, err)
	}
	if first.Equal(second) || !first.Equal(first.Clone()) {
		t.Fatal("Equal returned the wrong result")
	}
	encoded, err := jsonv2.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	var decoded metadata.Extensions
	if err := jsonv2.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.Equal(first) {
		t.Fatalf("round trip = %s", encoded)
	}
}

func TestEmptyExtensionsHaveOneRepresentation(t *testing.T) {
	var zero metadata.Extensions
	for _, input := range []string{"null", "{}"} {
		var decoded metadata.Extensions
		if err := decoded.Set("provider/old", true); err != nil {
			t.Fatal(err)
		}
		if err := jsonv2.Unmarshal([]byte(input), &decoded); err != nil {
			t.Fatal(err)
		}
		if !decoded.IsZero() || !decoded.Equal(zero) || !decoded.Clone().Equal(zero) {
			t.Fatalf("%s did not clear the extensions", input)
		}
		wire, err := jsonv2.Marshal(decoded)
		if err != nil || string(wire) != "null" {
			t.Fatalf("encoded %s as %s: %v", input, wire, err)
		}
	}

	var settings, empty metadata.Extensions
	if err := jsonv2.Unmarshal([]byte(`{"provider/options":{}}`), &settings); err != nil {
		t.Fatal(err)
	}
	settings.Merge(empty)
	if err := jsonv2.Unmarshal([]byte(`{"provider/new":1,"invalid":true}`), &settings); err == nil {
		t.Fatal("accepted an invalid key")
	}
	wire, err := jsonv2.Marshal(settings)
	if err != nil || string(wire) != `{"provider/options":{}}` {
		t.Fatalf("lost explicit empty option or kept a partial update: %s, %v", wire, err)
	}
}

func TestExtensionsValidateKeySegments(t *testing.T) {
	var extensions metadata.Extensions
	for _, key := range []string{"", "provider", "/name", "provider/", "provider/name/extra", "provider /name", "provider/na me"} {
		if err := extensions.Set(key, true); err == nil {
			t.Errorf("Set(%q) accepted invalid key", key)
		}
	}
	if err := extensions.Set("供应商.v2_0/选项-name1", true); err != nil {
		t.Fatalf("Set() rejected valid Unicode key: %v", err)
	}
}

func TestExtensionNamespaceMatchesTheKeyGrammar(t *testing.T) {
	for _, namespace := range []string{"openai", "azure-openai", "x.ai", "vertex_ai"} {
		if err := metadata.ValidateExtensionNamespace(namespace); err != nil {
			t.Errorf("namespace %q rejected: %v", namespace, err)
		}
		var extensions metadata.Extensions
		if err := extensions.Set(namespace+"/request", true); err != nil {
			t.Errorf("an admitted namespace %q cannot name a key: %v", namespace, err)
		}
	}
	for _, namespace := range []string{"", "my provider", "a/b", " openai", "open:ai"} {
		if err := metadata.ValidateExtensionNamespace(namespace); err == nil {
			t.Errorf("namespace %q admitted", namespace)
		}
	}
}
