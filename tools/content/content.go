// Package content preserves arbitrary tool-response bytes in a readable JSON
// representation. Valid UTF-8 remains text; other bytes use explicit base64.
package content

import (
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidContent = errors.New("tools/content: invalid encoded bytes")

// Content is an immutable byte sequence. Its zero value is empty content.
// A UTF-8 prefix cut in the middle of a character remains recoverable bytes;
// encoding never replaces invalid bytes with a Unicode replacement character.
type Content struct {
	data string
}

func New(data []byte) Content { return Content{data: string(data)} }

func (c Content) Bytes() []byte { return []byte(c.data) }

func (Content) JSONSchemaModel() any {
	return contentWire[string]{}
}

// Text reports whether the entire content is valid UTF-8. It never guesses an
// encoding or repairs a truncated sequence.
func (c Content) Text() (string, bool) {
	if !utf8.ValidString(c.data) {
		return "", false
	}
	return c.data, true
}

func (c *Content) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if text, valid := c.Text(); valid {
		return jsoncodec.Encode(encoder, &contentWire[string]{Encoding: encodingUTF8, Data: text})
	}
	return jsoncodec.Encode(encoder, &contentWire[[]byte]{Encoding: encodingBase64, Data: c.Bytes()})
}

func (c *Content) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	var wire contentWire[*string]
	if err := jsoncodec.Admit(decoder, &wire, ErrInvalidContent, "content", nil); err != nil {
		return err
	}
	if wire.Data == nil {
		return fmt.Errorf("%w: data is required", ErrInvalidContent)
	}
	data := *wire.Data
	switch wire.Encoding {
	case encodingUTF8:
	case encodingBase64:
		// Strict refuses stray padding bits, but every base64 decoder skips line breaks.
		if strings.ContainsAny(data, "\r\n") {
			return fmt.Errorf("%w: data must use canonical base64", ErrInvalidContent)
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(data)
		if err != nil {
			return fmt.Errorf("%w: decode base64 data: %w", ErrInvalidContent, err)
		}
		if utf8.Valid(decoded) {
			return fmt.Errorf("%w: valid UTF-8 must use utf8 encoding", ErrInvalidContent)
		}
		data = string(decoded)
	default:
		return fmt.Errorf("%w: unsupported encoding %q", ErrInvalidContent, wire.Encoding)
	}
	c.data = data
	return nil
}

type encoding string

const (
	encodingUTF8   encoding = "utf8"
	encodingBase64 encoding = "base64"
)

func (encoding) JSONSchemaEnum() []string {
	return []string{string(encodingUTF8), string(encodingBase64)}
}

type contentWire[Data any] struct {
	Encoding encoding `json:"encoding"`
	Data     Data     `json:"data"`
}
