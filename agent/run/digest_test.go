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

func TestDigestAppendsCanonicalTextWithoutReplacingItsPrefix(t *testing.T) {
	digest := ComputeDigest([]byte("abc"))
	const want = "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if text, err := digest.AppendText([]byte("key=")); err != nil || string(text) != "key="+want || digest.String() != want {
		t.Fatalf("appended %q for %q: %v", text, digest, err)
	}
	if text, err := (Digest{}).AppendText([]byte("key=")); !errors.Is(err, ErrInvalidDigest) || string(text) != "key=" {
		t.Fatalf("missing digest changed prefix: %q, %v", text, err)
	}
}
