package jsonschema

import (
	"fmt"
	"mime"
	"regexp"
	"strings"

	validation "github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	// Base64Format is the base64 text accepted by the standard JSON byte codec.
	Base64Format = "base64"
	// MediaTypeFormat requires a MIME type/subtype with well-formed parameters.
	MediaTypeFormat = "media-type"
)

var base64Text = regexp.MustCompile(`^[A-Za-z0-9+/]*={0,2}$`)

// ValidBase64 checks standard padding and alphabet without decoding the payload.
// Unlike a MIME transfer encoding, a JSON byte string cannot contain line breaks.
func ValidBase64(value string) bool {
	return len(value)%4 == 0 && base64Text.MatchString(value)
}

// ParseMediaType checks the entire declaration and returns the lowercase
// type/subtype. The MIME parser alone also accepts bare disposition tokens.
func ParseMediaType(value string) (string, error) {
	name, _, err := mime.ParseMediaType(value)
	if err != nil {
		return "", err
	}
	if !strings.Contains(name, "/") {
		return "", fmt.Errorf("missing subtype in %q", name)
	}
	return name, nil
}

func registerFormats(compiler *validation.Compiler) {
	register := func(name string, valid func(string) bool) {
		compiler.RegisterFormat(&validation.Format{Name: name, Validate: func(value any) error {
			if text, ok := value.(string); ok && !valid(text) {
				return fmt.Errorf("invalid %s", name)
			}
			return nil
		}})
	}
	register(ResourceURIFormat, ValidResourceURI)
	register(Base64Format, ValidBase64)
	register(MediaTypeFormat, func(value string) bool {
		_, err := ParseMediaType(value)
		return err == nil
	})
}
