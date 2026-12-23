package chat

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/internal/ptr"
	"github.com/Tangerg/scope/core/internal/tokencount"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidUsage = errors.New("chat: invalid usage")

// Usage holds the token counts of one response. A nil breakdown was not
// reported; a zero one was.
type Usage struct {
	// InputTokens includes the tokens read from and written to a provider's
	// cache, which the breakdowns count separately.
	InputTokens           int64  `json:"input_tokens,omitzero" jsonschema:"minimum=0"`
	OutputTokens          int64  `json:"output_tokens,omitzero" jsonschema:"minimum=0"`
	ReasoningTokens       *int64 `json:"reasoning_tokens,omitzero" jsonschema:"minimum=0"`
	CacheReadInputTokens  *int64 `json:"cache_read_input_tokens,omitzero" jsonschema:"minimum=0"`
	CacheWriteInputTokens *int64 `json:"cache_write_input_tokens,omitzero" jsonschema:"minimum=0"`
}

// TotalTokens adds InputTokens and OutputTokens, which include the breakdowns.
func (u Usage) TotalTokens() int64 {
	return u.InputTokens + u.OutputTokens
}

func (u Usage) Validate() error {
	if err := tokencount.Validate(&u.InputTokens, &u.OutputTokens); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidUsage, err)
	}
	if err := validateTokenSubset("reasoning_tokens", u.ReasoningTokens, u.OutputTokens); err != nil {
		return err
	}
	if err := validateTokenSubset("cache_read_input_tokens", u.CacheReadInputTokens, u.InputTokens); err != nil {
		return err
	}
	if err := validateTokenSubset("cache_write_input_tokens", u.CacheWriteInputTokens, u.InputTokens); err != nil {
		return err
	}
	if u.CacheReadInputTokens != nil && u.CacheWriteInputTokens != nil && *u.CacheWriteInputTokens > u.InputTokens-*u.CacheReadInputTokens {
		return fmt.Errorf("%w: cache read and write partitions must not exceed input_tokens", ErrInvalidUsage)
	}
	return nil
}

func (u Usage) Clone() Usage {
	clone := u
	clone.ReasoningTokens = ptr.Clone(u.ReasoningTokens)
	clone.CacheReadInputTokens = ptr.Clone(u.CacheReadInputTokens)
	clone.CacheWriteInputTokens = ptr.Clone(u.CacheWriteInputTokens)
	return clone
}

func validateTokenSubset(name string, value *int64, total int64) error {
	if value == nil {
		return nil
	}
	if *value < 0 || *value > total {
		return fmt.Errorf("%w: %s must be between zero and its total", ErrInvalidUsage, name)
	}
	return nil
}

func (u *Usage) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := u.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireUsage)(u))
}

func (u *Usage) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireUsage)(u), ErrInvalidUsage, "chat usage", func(value *wireUsage) error {
		return (*Usage)(value).Validate()
	})
}

type wireUsage Usage

func (Usage) JSONSchemaModel() any { return wireUsage{} }
