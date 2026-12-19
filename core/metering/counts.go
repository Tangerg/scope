package metering

import (
	"encoding/json/jsontext"
	"errors"

	"github.com/Tangerg/scope/core/chat"
)

// Count distinguishes a measured zero from an unreported dimension.
// The zero value is unreported.
type Count struct {
	n     int64
	known bool
}

// Reported marks n as observed, including an explicit zero.
func Reported(n int64) Count { return Count{n: n, known: true} }

func (c Count) Value() (int64, bool) { return c.n, c.known }

func (c Count) MarshalJSONTo(enc *jsontext.Encoder) error {
	if !c.known {
		return enc.WriteToken(jsontext.Null)
	}
	return enc.WriteToken(jsontext.Int(c.n))
}

func (c *Count) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	token, err := dec.ReadToken()
	if err != nil {
		return err
	}
	switch token.Kind() {
	case jsontext.KindNull:
		*c = Count{}
		return nil
	case jsontext.KindNumber:
		n, err := token.Int()
		if err != nil {
			return err
		}
		*c = Reported(n)
		return nil
	default:
		return errors.New("metering: expected a token count")
	}
}

func (Count) JSONSchemaModel() any { return int64(0) }

func optional(n *int64) Count {
	if n == nil {
		return Count{}
	}
	return Reported(*n)
}

func (c Count) pointer() *int64 {
	if !c.known {
		return nil
	}
	return &c.n
}

// Counts holds the dimensions reported by a single invocation.
// The zero value is missing usage.
type Counts struct {
	Input      Count `json:"input_tokens,omitzero" jsonschema:"minimum=0"`
	Output     Count `json:"output_tokens,omitzero" jsonschema:"minimum=0"`
	Reasoning  Count `json:"reasoning_tokens,omitzero" jsonschema:"minimum=0"`
	CacheRead  Count `json:"cache_read_input_tokens,omitzero" jsonschema:"minimum=0"`
	CacheWrite Count `json:"cache_write_input_tokens,omitzero" jsonschema:"minimum=0"`
}

// Total returns the known subtotal and whether both totals were measured.
// Breakdowns are already included in those dimensions.
func (c Counts) Total() (int64, bool) {
	return c.Input.n + c.Output.n, c.Input.known && c.Output.known
}

func (c Counts) validate() error {
	if !c.Input.known && (c.CacheRead.known || c.CacheWrite.known) || !c.Output.known && c.Reasoning.known {
		return errors.New("metering: a token breakdown requires its total")
	}
	return (chat.Usage{
		InputTokens:           c.Input.n,
		OutputTokens:          c.Output.n,
		ReasoningTokens:       c.Reasoning.pointer(),
		CacheReadInputTokens:  c.CacheRead.pointer(),
		CacheWriteInputTokens: c.CacheWrite.pointer(),
	}).Validate()
}
