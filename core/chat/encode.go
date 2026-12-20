package chat

import (
	"encoding/json/jsontext"
	"fmt"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Nested codecs own their values. Keep each enclosing error category in the
// chain, as jsoncodec.Admit does on decode, without revalidating the children.
func encode[T any](encoder *jsontext.Encoder, wire *T, invalid error) error {
	if err := jsoncodec.Encode(encoder, wire); err != nil {
		return fmt.Errorf("%w: %w", invalid, err)
	}
	return nil
}
