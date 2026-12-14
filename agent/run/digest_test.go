package run

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"
)

func TestDigestHasOneCanonicalText(t *testing.T) {
	want := ComputeDigest([]byte("program content"))
	if parsed, err := ParseDigest(want.String()); err != nil || parsed != want {
		t.Fatalf("ParseDigest() = %q, %v; want %q", parsed, err, want)
	}
	var decoded Digest
	if err := jsonv2.Unmarshal(controlValue(jsonv2.Marshal(want)), &decoded); err != nil || decoded != want {
		t.Fatalf("decoded Digest = %q, %v; want %q", decoded, err, want)
	}
	for _, value := range []string{"", "sha256:abc", "SHA256:abc", "sha256:FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF"} {
		if _, err := ParseDigest(value); !errors.Is(err, ErrInvalidDigest) {
			t.Fatalf("ParseDigest(%q) error = %v, want ErrInvalidDigest", value, err)
		}
	}
}
