// Package tokencount owns the range of reported usage across modalities.
package tokencount

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Validate checks the counts that were reported. Each protocol decides
// which dimensions must be present.
func Validate(input, output *int64) error {
	if input != nil && *input < 0 {
		return errors.New("input_tokens must not be negative")
	}
	if output != nil && *output < 0 {
		return errors.New("output_tokens must not be negative")
	}
	if input != nil && output != nil && *output > math.MaxInt64-*input {
		return errors.New("total token count overflows int64")
	}
	return nil
}

// DecodeInput admits an input-only report atomically. A missing field
// means no count was reported and cannot stand for an explicit zero.
func DecodeInput(decoder *jsontext.Decoder, dst *int64, invalid error) error {
	type inputWire struct {
		Input *int64 `json:"input_tokens"`
	}
	wire, err := jsoncodec.Decode[inputWire](decoder)
	if err != nil {
		return fmt.Errorf("%w: decode usage: %w", invalid, err)
	}
	if wire.Input == nil {
		return fmt.Errorf("%w: usage requires input_tokens", invalid)
	}
	if err := Validate(wire.Input, nil); err != nil {
		return fmt.Errorf("%w: %w", invalid, err)
	}
	*dst = *wire.Input
	return nil
}
