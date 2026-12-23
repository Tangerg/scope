package textread

import (
	"bytes"
	"errors"
	"unicode/utf8"
)

const nulByte = '\x00'

var ErrInvalidText = errors.New("textread: input must be valid UTF-8 without NUL")

// Validate returns an [ErrInvalidText] unless text is valid UTF-8 without a NUL
// byte.
func Validate(text []byte) error {
	if !utf8.Valid(text) || bytes.IndexByte(text, nulByte) >= 0 {
		return ErrInvalidText
	}
	return nil
}
