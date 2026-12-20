package run

import (
	"crypto/sha256"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
)

const digestPrefix = "sha256:"

var ErrInvalidDigest = errors.New("run: invalid digest")

// Digest is a canonical SHA-256 content identity. Its zero value is invalid.
type Digest struct{ identity }

func ParseDigest(value string) (Digest, error) {
	encoded, found := strings.CutPrefix(value, digestPrefix)
	if !found || len(encoded) != sha256.Size*2 || encoded != strings.ToLower(encoded) {
		return Digest{}, ErrInvalidDigest
	}
	var sum [sha256.Size]byte
	if _, err := hex.Decode(sum[:], []byte(encoded)); err != nil {
		return Digest{}, fmt.Errorf("%w: %w", ErrInvalidDigest, err)
	}
	return Digest{identity{value: value}}, nil
}

// Hashes identify canonical bytes. Protocol owners must normalize equivalent
// JSON before hashing so representation details cannot create another identity.
func ComputeDigest(data []byte) Digest {
	sum := sha256.Sum256(data)
	return digestFromSum(sum[:])
}

// digestJSON hashes a deterministic wire value without retaining its encoded
// bytes. Callers with canonical Payload bytes use ComputeDigest directly.
func digestJSON(value any) (Digest, error) {
	hash := sha256.New()
	if err := jsonv2.MarshalWrite(hash, value, jsonv2.Deterministic(true)); err != nil {
		return Digest{}, err
	}
	var sum [sha256.Size]byte
	return digestFromSum(hash.Sum(sum[:0])), nil
}

func digestFromSum(sum []byte) Digest {
	var text [len(digestPrefix) + sha256.Size*2]byte
	copy(text[:], digestPrefix)
	hex.Encode(text[len(digestPrefix):], sum)
	return Digest{identity{value: string(text[:])}}
}

func (d Digest) hex() string {
	encoded, _ := strings.CutPrefix(d.value, digestPrefix)
	return encoded
}

func (d Digest) AppendText(dst []byte) ([]byte, error) {
	if !d.Valid() {
		return dst, ErrInvalidDigest
	}
	return append(dst, d.value...), nil
}

func (d Digest) MarshalText() ([]byte, error) { return d.AppendText(nil) }

func (d *Digest) UnmarshalText(text []byte) error {
	value, err := ParseDigest(string(text))
	if err != nil {
		return err
	}
	*d = value
	return nil
}
