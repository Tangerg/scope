package jsonschema_test

import (
	jsonv2 "encoding/json/v2"
	"testing"

	"github.com/Tangerg/scope/jsonschema"
)

func TestResourceURIFormat(t *testing.T) {
	schema := jsonschema.MustParse([]byte(`{"type":"string","format":"resource-uri"}`))
	for _, test := range []struct {
		value string
		valid bool
	}{
		{"https://example.com/a", true},
		{"mailto:someone@example.com", true},
		{"https://例子.test/值?x=é#🧪", true},
		{"urn:x\u3000y", false},
		{"file:///tmp/a", true},
		{"urn:isbn:0-1#part", true},
		{"custom:/", true},
		{"data:text/plain,x%20y", true},
		{"https://a:b@[2001:db8::1]:65535/x%20y?q=:?#x/y", true},
		{"custom://[::ffff:192.0.2.1]:0/", true},
		{"/a/b", false},
		{"https:", false},
		{"https://example.com/a b", false},
		{"mailto:a b", false},
		{" https://example.com", false},
		{"https://exa mple.com", false},
		{"", false},
		{"urn:", false},
		{"file://", false},
		{"HTTPS:///path", false},
		{"http:/path", false},
		{"https://a]", false},
		{"http://example.com:65537/", false},
		{"file://host:8/x", false},
		{"file://user@host/x", false},
		{"https://[fe80::1%25en0]/", false},
		{"https://%25/abc", false},
		{"https://:8/abc", false},
		{"https://[192.0.2.1]", false},
		{"https://[:::]", false},
		{"https://x:", false},
		{"https://a@b@host/x", false},
		{"https://host/x{y}", false},
		{"urn:a%3", false},
		{"urn:a?bad=%", false},
		{"urn:a#b#c", false},
		{"urn:a\n", false},
		{"custom:///a", true},
		{"https://[::1]x/", false},
		{"https://user@/x", false},
		{"urn:a%zz", false},
		{"1a:b", false},
	} {
		t.Run(test.value, func(t *testing.T) {
			raw, err := jsonv2.Marshal(test.value)
			if err != nil {
				t.Fatal(err)
			}
			if direct, compiled := jsonschema.ValidResourceURI(test.value), schema.Validate(raw) == nil; direct != test.valid || compiled != test.valid {
				t.Fatalf("%q: direct=%t, schema=%t, want %t", test.value, direct, compiled, test.valid)
			}
		})
	}
}
